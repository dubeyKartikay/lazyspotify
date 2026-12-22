package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/dubeyKartikay/lazyspotify/core/logger"
	coreplayer "github.com/dubeyKartikay/lazyspotify/core/player"
	"github.com/dubeyKartikay/lazyspotify/librespot"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/common"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/player"
)

const (
	// connectTimeout covers go-librespot's 10s request pickup plus its 15s
	// detached Connect operation budget with margin.
	connectTimeout         = 30 * time.Second
	transferConfirmTimeout = 5 * time.Second
	metaRetryCooldown      = 15 * time.Second
	sessionPollInterval    = 3 * time.Second
)

var (
	aesKeyRe      = regexp.MustCompile(`(?i)aes key`)
	aesKeyCode1Re = regexp.MustCompile(`(?i)\bcode 1\b`)
)

// coalescer serializes rapid remote adjustments so at most one write is in
// flight while keeping only the latest queued value.
type coalescer struct {
	busy bool
	next *int
}

func (c *coalescer) submit(v int) bool {
	if c.busy {
		c.next = &v
		return false
	}
	c.busy = true
	return true
}

func (c *coalescer) complete() (int, bool) {
	c.busy = false
	if c.next == nil {
		return 0, false
	}
	v := *c.next
	c.next, c.busy = nil, true
	return v, true
}

func (c *coalescer) active() bool { return c.busy || c.next != nil }

type connectState struct {
	target                                                 coreplayer.PlaybackTarget
	targetGen, clusterSeq, fetchSeq, seekEpoch             uint64
	devices                                                []models.ConnectDevice
	lastCluster                                            *models.ConnectDevicesResponse
	trackURI                                               string
	metaFetchingURI, metaFailedURI                         string
	metaFailedAt                                           time.Time
	trackMeta                                              map[string]common.SongInfo
	transferring, transferReconciling, bayOpen, bayLoading bool
	bayCursor                                              int
	bayErr                                                 string
	seek, volume                                           coalescer
}

type (
	connectDevicesMsg struct {
		fetchSeq, baseClusterSeq uint64
		cluster                  *models.ConnectDevicesResponse
		err                      error
	}
	deviceTransferMsg struct {
		gen  uint64
		name string
		err  error
	}
	deviceTransferTimeoutMsg struct{ gen uint64 }
	localStatusMsg           struct {
		gen, baseLocalSeq uint64
		status            *models.StatusResponse
	}
	remoteTrackMetaMsg struct {
		uri  string
		song common.SongInfo
		err  error
	}
	remoteTrackMetaRetryMsg struct {
		gen uint64
		uri string
	}
	remoteWriteDoneMsg struct {
		isVolume   bool
		gen, epoch uint64
		action     string
		err        error
	}
	sessionPollMsg       struct{}
	sessionPollResultMsg struct{ ready bool }
)

func formatPlaybackError(ev *models.PlaybackErrorEventData) string {
	if ev == nil {
		return "Playback failed"
	}
	if ev.Kind == "restricted" && aesKeyRe.MatchString(ev.Message) {
		detail := ev.Message
		if aesKeyCode1Re.MatchString(ev.Message) {
			detail = "code 1"
		}
		return fmt.Sprintf("Spotify refused local audio key (%s) — press d to play on another Connect device", detail)
	}
	switch {
	case ev.Stage == "session":
		return "Spotify session lost — reconnecting…"
	case ev.Kind == "rate_limited":
		return "Spotify rate-limited playback — wait a moment and retry"
	case ev.Message != "":
		return "Playback error: " + ev.Message
	case ev.Kind != "":
		return fmt.Sprintf("Playback failed (%s)", ev.Kind)
	default:
		return "Playback failed"
	}
}

func commandContext(target coreplayer.PlaybackTarget) (context.Context, context.CancelFunc) {
	if target.IsRemote() {
		return context.WithTimeout(context.Background(), connectTimeout)
	}
	return context.Background(), func() {}
}

func (m *Model) isRemoteTarget() bool { return m.connect.target.IsRemote() }

func (m *Model) deviceBayState() player.DeviceBayState {
	var np *models.ConnectNowPlaying
	if m.connect.lastCluster != nil {
		np = m.connect.lastCluster.NowPlaying
	}
	return player.DeviceBayState{
		Open: m.connect.bayOpen, Devices: m.connect.devices, Target: m.connect.target,
		NowPlaying: np, Cursor: m.connect.bayCursor, Loading: m.connect.bayLoading, ErrMsg: m.connect.bayErr,
	}
}

func (m *Model) selectTargetCursor() {
	if len(m.connect.devices) == 0 {
		m.connect.bayCursor = -1
		return
	}
	m.connect.bayCursor = max(0, slices.IndexFunc(m.connect.devices, m.connect.target.Matches))
}

func (m *Model) openDeviceBay() tea.Cmd {
	m.connect.bayOpen, m.connect.bayErr = true, ""
	if m.player == nil {
		m.connect.bayLoading, m.connect.bayErr = false, "Player is not ready yet"
		m.updatePlayerStatus()
		return nil
	}
	m.connect.bayLoading = true
	m.selectTargetCursor()
	m.updatePlayerStatus()
	return m.fetchConnectDevicesCmd()
}

func (m *Model) closeDeviceBay() {
	m.connect.bayOpen, m.connect.bayErr = false, ""
	m.updatePlayerStatus()
}

func (m *Model) fetchConnectDevicesCmd() tea.Cmd {
	p := m.player
	if p == nil {
		return nil
	}
	m.connect.fetchSeq++
	fSeq, cSeq := m.connect.fetchSeq, m.connect.clusterSeq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		defer cancel()
		cluster, err := p.GetConnectDevices(ctx)
		return connectDevicesMsg{fetchSeq: fSeq, baseClusterSeq: cSeq, cluster: cluster, err: err}
	}
}

func (m *Model) fetchLocalStatusCmd(gen uint64) tea.Cmd {
	p := m.player
	if p == nil {
		return nil
	}
	baseSeq := m.localEventSeq
	return func() tea.Msg {
		status, err := p.GetStatus(context.Background())
		if err != nil {
			return nil
		}
		return localStatusMsg{gen: gen, baseLocalSeq: baseSeq, status: status}
	}
}

func scheduleSessionPollCmd() tea.Cmd {
	return tea.Tick(sessionPollInterval, func(time.Time) tea.Msg { return sessionPollMsg{} })
}

func (m *Model) checkSessionRecoveryCmd() tea.Cmd {
	p := m.player
	if p == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return sessionPollResultMsg{ready: p.IsPlaybackReady(ctx)}
	}
}

func (m *Model) recoverSession() tea.Cmd {
	m.sessionLost, m.playerReady, m.playbackErrActive = false, true, false
	if !m.isRemoteTarget() {
		m.mediaCenter.SetDisplay(fmt.Sprintf("Output: %s (local)", m.connect.target.DisplayName()))
		return tea.Batch(m.fetchConnectDevicesCmd(), m.fetchLocalStatusCmd(m.connect.targetGen))
	}
	return m.fetchConnectDevicesCmd()
}

func (m *Model) resetRemoteSeek() {
	m.connect.seek = coalescer{}
	m.connect.seekEpoch++
}

func (m *Model) fetchRemoteTrackMetaCmd(uri string) tea.Cmd {
	c := m.spotifyClient
	if c == nil || !strings.HasPrefix(uri, "spotify:track:") || m.connect.metaFetchingURI == uri {
		return nil
	}
	if m.connect.metaFailedURI == uri && time.Since(m.connect.metaFailedAt) < metaRetryCooldown {
		return nil
	}
	m.connect.metaFetchingURI = uri
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		t, err := c.GetTrack(ctx, uri)
		if err != nil {
			return remoteTrackMetaMsg{uri: uri, err: err}
		}
		return remoteTrackMetaMsg{uri: uri, song: common.SongInfo{
			Title: t.Name, Artist: joinArtists(t.Artists), Album: t.Album.Name, Duration: int(t.Duration),
		}}
	}
}

func (m *Model) cacheTrackMeta(uri string, song common.SongInfo) {
	if uri == "" || song.Title == "" {
		return
	}
	if m.connect.trackMeta == nil {
		m.connect.trackMeta = make(map[string]common.SongInfo)
	}
	if prev, ok := m.connect.trackMeta[uri]; ok && song.Duration <= 0 {
		song.Duration = prev.Duration
	}
	m.connect.trackMeta[uri] = song
}

func (m *Model) applyCluster(cluster *models.ConnectDevicesResponse) tea.Cmd {
	if cluster == nil {
		return nil
	}
	wasEmpty := len(m.connect.devices) == 0
	prevID := ""
	if m.connect.bayCursor >= 0 && m.connect.bayCursor < len(m.connect.devices) {
		prevID = m.connect.devices[m.connect.bayCursor].ID
	}
	m.connect.lastCluster = cluster
	m.connect.devices = orderConnectDevices(cluster.Devices)
	if len(m.connect.devices) > 0 {
		m.connect.bayErr = ""
	}
	switch {
	case len(m.connect.devices) == 0:
		m.connect.bayCursor = -1
	case wasEmpty && m.connect.bayOpen:
		m.selectTargetCursor()
	case prevID != "":
		m.connect.bayCursor = slices.IndexFunc(m.connect.devices, func(d models.ConnectDevice) bool { return d.ID == prevID })
	}

	if !m.isRemoteTarget() {
		if m.connect.transferring && cluster.ActiveDeviceID != "" {
			idx := slices.IndexFunc(m.connect.devices, func(d models.ConnectDevice) bool { return d.ID == cluster.ActiveDeviceID })
			if idx >= 0 && m.connect.devices[idx].IsSelf {
				m.connect.transferring, m.connect.transferReconciling = false, false
				return m.fetchLocalStatusCmd(m.connect.targetGen)
			}
		}
		return nil
	}

	target := m.connect.target
	idx := slices.IndexFunc(m.connect.devices, func(d models.ConnectDevice) bool { return d.ID == target.DeviceID })
	if idx < 0 || m.connect.devices[idx].IsOffline {
		m.playing, m.songInfo, m.connect.trackURI = false, common.SongInfo{}, ""
		m.resetRemoteSeek()
		m.mediaCenter.SetDisplay(fmt.Sprintf("%s is offline — press d to switch output", target.DisplayName()))
		return nil
	}
	if !m.connect.volume.active() {
		m.volumeInfo = common.VolumeInfo{Volume: m.connect.devices[idx].Volume, Max: coreplayer.MaxRemoteVolume}
	}
	if cluster.ActiveDeviceID != target.DeviceID || cluster.NowPlaying == nil {
		m.playing, m.songInfo, m.connect.trackURI = false, common.SongInfo{}, ""
		m.resetRemoteSeek()
		if cluster.ActiveDeviceID == target.DeviceID {
			m.connect.transferring, m.connect.transferReconciling = false, false
		}
		if m.connect.transferring {
			m.mediaCenter.SetDisplay(fmt.Sprintf("Transferring to %s…", target.DisplayName()))
		} else {
			m.mediaCenter.SetDisplay(fmt.Sprintf("Ready on %s — pick a track", target.DisplayName()))
		}
		return nil
	}

	m.connect.transferring, m.connect.transferReconciling = false, false
	np := cluster.NowPlaying
	if np.TrackURI != m.connect.trackURI {
		m.resetRemoteSeek()
		m.connect.metaFailedURI = ""
	}
	m.playing, m.playbackErrActive, m.connect.trackURI = np.Playing, false, np.TrackURI
	pos := np.Position
	if m.connect.seek.active() {
		pos = m.songInfo.Position
	}
	song := common.SongInfo{Title: np.TrackName, Artist: np.ArtistName, Album: np.AlbumName, Position: pos, Duration: np.Duration}
	if cached, ok := m.connect.trackMeta[np.TrackURI]; ok {
		if song.Title == "" {
			song.Title, song.Artist, song.Album = cached.Title, cached.Artist, cached.Album
		}
		if song.Duration <= 0 {
			song.Duration = cached.Duration
		}
	}
	if song.Title != "" {
		m.cacheTrackMeta(np.TrackURI, song)
	}
	m.songInfo = song
	if song.Title != "" {
		m.mediaCenter.SetDisplayFromSong(song)
		return nil
	}
	state := "Paused"
	if np.Playing {
		state = "Playing"
	}
	m.mediaCenter.SetDisplay(fmt.Sprintf("%s on %s…", state, target.DisplayName()))
	return m.fetchRemoteTrackMetaCmd(np.TrackURI)
}

func (m *Model) handleDeviceBayInput(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keys.Cancel, m.keys.Devices) {
		m.closeDeviceBay()
		return nil
	}
	n := len(m.connect.devices)
	switch k := msg.String(); k {
	case "up", "k", "down", "j":
		if n == 0 {
			return nil
		}
		if k == "up" || k == "k" {
			if m.connect.bayCursor < 0 {
				m.connect.bayCursor = n - 1
			} else {
				m.connect.bayCursor = max(0, m.connect.bayCursor-1)
			}
		} else if m.connect.bayCursor < 0 {
			m.connect.bayCursor = 0
		} else {
			m.connect.bayCursor = min(n-1, m.connect.bayCursor+1)
		}
		m.updatePlayerStatus()
	case "r":
		if m.player == nil {
			m.connect.bayErr = "Player is not ready yet"
		} else {
			m.connect.bayLoading, m.connect.bayErr = true, ""
		}
		m.updatePlayerStatus()
		return m.fetchConnectDevicesCmd()
	case "enter":
		if m.connect.bayCursor < 0 || m.connect.bayCursor >= n {
			return nil
		}
		dev := m.connect.devices[m.connect.bayCursor]
		switch {
		case m.connect.transferring:
			m.connect.bayErr = "Transfer in progress…"
		case dev.IsOffline:
			m.connect.bayErr = dev.Name + " is offline"
		default:
			m.closeDeviceBay()
			return m.selectConnectDevice(dev)
		}
		m.updatePlayerStatus()
	}
	return nil
}

func (m *Model) selectConnectDevice(dev models.ConnectDevice) tea.Cmd {
	if m.player == nil || m.connect.target.Matches(dev) {
		return nil
	}
	m.connect.targetGen++
	m.localEventSeq++
	gen := m.connect.targetGen
	m.connect.target = coreplayer.TargetForDevice(dev)
	m.playbackErrActive, m.playing, m.songInfo = false, false, common.SongInfo{}
	m.connect.trackURI, m.connect.volume = "", coalescer{}
	m.connect.transferring, m.connect.transferReconciling = false, false
	m.resetRemoteSeek()

	activeID := ""
	if m.connect.lastCluster != nil {
		activeID = m.connect.lastCluster.ActiveDeviceID
	}
	hasOther := activeID != "" && activeID != dev.ID
	var cmds []tea.Cmd

	if dev.IsSelf {
		m.volumeInfo = common.VolumeInfo{}
	} else {
		m.volumeInfo = common.VolumeInfo{Volume: dev.Volume, Max: coreplayer.MaxRemoteVolume}
	}

	name := m.connect.target.DisplayName()
	switch {
	case hasOther && dev.CanTransfer && dev.ID != "":
		m.connect.transferring = true
		m.mediaCenter.SetDisplay(fmt.Sprintf("Transferring to %s…", name))
		p, id := m.player, dev.ID
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
			defer cancel()
			err := p.TransferPlayback(ctx, id)
			if err != nil {
				logger.Log.Warn().Err(err).Str("device_id", id).Msg("failed transferring playback")
			}
			return deviceTransferMsg{gen: gen, name: name, err: err}
		})
	case dev.IsSelf:
		m.mediaCenter.SetDisplay(fmt.Sprintf("Output: %s (local)", name))
		cmds = append(cmds, m.fetchLocalStatusCmd(gen))
	case hasOther && !dev.CanTransfer:
		m.mediaCenter.SetDisplay(fmt.Sprintf("%s doesn't accept transfers — pick a track to play", name))
	default:
		m.mediaCenter.SetDisplay("Output: " + name)
		cmds = append(cmds, m.applyCluster(m.connect.lastCluster))
	}
	m.updatePlayerStatus()
	return tea.Batch(cmds...)
}

func (m *Model) rollbackRemoteWrite(isVolume bool) {
	c := m.connect.lastCluster
	if c == nil {
		return
	}
	if isVolume {
		if i := slices.IndexFunc(c.Devices, func(d models.ConnectDevice) bool { return d.ID == m.connect.target.DeviceID }); i >= 0 {
			m.volumeInfo = common.VolumeInfo{Volume: c.Devices[i].Volume, Max: coreplayer.MaxRemoteVolume}
			m.updatePlayerStatus()
		}
		return
	}
	if c.NowPlaying != nil && c.ActiveDeviceID == m.connect.target.DeviceID {
		m.songInfo.Position = c.NowPlaying.Position
		m.updatePlayerStatus()
	}
}

func formatConnectErr(err error) string {
	if errors.Is(err, librespot.ErrConnectUnavailable) {
		return "No devices reported yet — press r"
	}
	return fmt.Sprintf("Load failed: %v", err)
}

func orderConnectDevices(devices []models.ConnectDevice) []models.ConnectDevice {
	out := slices.Clone(devices)
	rank := func(ok bool) int {
		if ok {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b models.ConnectDevice) int {
		return cmp.Or(
			cmp.Compare(rank(a.IsSelf), rank(b.IsSelf)),
			cmp.Compare(rank(!a.IsOffline), rank(!b.IsOffline)),
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID, b.ID),
		)
	})
	return out
}
