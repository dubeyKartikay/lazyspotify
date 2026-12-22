package app

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	uiauth "github.com/dubeyKartikay/lazyspotify/ui/v1/auth"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/common"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/mediacenter"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/player"

	"github.com/dubeyKartikay/lazyspotify/core/logger"
	coreplayer "github.com/dubeyKartikay/lazyspotify/core/player"
	"github.com/dubeyKartikay/lazyspotify/core/ticker"
	"github.com/dubeyKartikay/lazyspotify/core/utils"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
	"github.com/dubeyKartikay/lazyspotify/spotify"
)

type Model struct {
	authModel          *uiauth.Model
	playing            bool
	playerReady        bool
	sessionLost        bool
	playbackErrActive  bool
	playReqID          uint64
	localEventSeq      uint64
	connect            connectState
	songInfo           common.SongInfo
	volumeInfo         common.VolumeInfo
	volumeOverlayUntil time.Time
	fatalErr           error
	player             *coreplayer.Player
	spotifyClient      *spotify.SpotifyClient
	deviceAuth         *models.DeviceAuth
	deviceAuthHint     string
	mediaCenter        mediacenter.Model
	width              int
	height             int
	help               help.Model
	keys               common.AppKeyMap
	requestHandlers    map[common.MediaRequestKind]func(common.MediaRequest) tea.Cmd
}

type mediaLoadedMsg struct {
	entities   []common.Entity
	kind       common.ListKind
	pagination common.PaginationInfo
	request    common.MediaRequest
}

type mediaLoadErrMsg struct {
	err     error
	request common.MediaRequest
}

type playTrackErrMsg struct {
	err       error
	panelKind common.ListKind
	reqID     uint64
	targetGen uint64
}

type playTrackOkMsg struct {
	panelKind common.ListKind
	reqID     uint64
	targetGen uint64
}
type startupCompleteMsg struct{}
type playerReadyMsg struct{}

type playerReadyErrMsg struct {
	err error
}

type daemonRestartErrMsg struct {
	err error
}

type playerEventMsg struct {
	event models.PlayerEvent
}

type playerEventsClosedMsg struct{}

type playPauseOkMsg struct {
	playing   bool
	targetGen uint64
}

type volumeChangedMsg struct {
	volumeInfo  common.VolumeInfo
	targetGen   uint64
	showOverlay bool
}

type transportErrMsg struct {
	err       error
	action    string
	targetGen uint64
}

type shuffleOkMsg struct {
	targetGen uint64
}

type fatalErrMsg struct {
	err error
}

type fatalQuitMsg struct{}

func NewModel() *Model {
	keys := common.NewAppKeyMap()
	model := &Model{
		authModel:   uiauth.NewModel(),
		mediaCenter: mediacenter.NewModel(keys),
		help:        newHelpModel(),
		keys:        keys,
	}
	model.requestHandlers = map[common.MediaRequestKind]func(common.MediaRequest) tea.Cmd{
		common.GetUserPlaylists:   model.handleGetUserPlaylists,
		common.GetSavedTracks:     model.handleGetSavedTracks,
		common.GetSavedAlbums:     model.handleGetSavedAlbums,
		common.GetFollowedArtists: model.handleGetFollowedArtists,
		common.SearchPlaylists:    model.handleSearchPlaylists,
		common.SearchTracks:       model.handleSearchTracks,
		common.SearchAlbums:       model.handleSearchAlbums,
		common.SearchArtists:      model.handleSearchArtists,
		common.GetPlaylistTracks:  model.handleGetPlaylistTracks,
		common.GetArtistAlbums:    model.handleGetArtistAlbums,
		common.GetAlbumTracks:     model.handleGetAlbumTracks,
		common.PlayTrack:          model.handlePlayTrackRequest,
	}
	return model
}

func newHelpModel() help.Model {
	h := help.New()
	h.ShowAll = false
	return h
}

func Run() error {
	model := NewModel()
	_, err := tea.NewProgram(model).Run()
	model.shutdown()
	return err
}

func (m *Model) Init() tea.Cmd {
	cmd := func() tea.Msg {
		err := m.start()
		if err != nil && m.authModel.State() == uiauth.Authenticated {
			return fatalErrMsg{err: err}
		}
		if m.authModel.State() == uiauth.NeedsAuth {
			return tea.Msg(m.authModel.State())
		}
		return startupCompleteMsg{}
	}
	return tea.Batch(cmd, ticker.StartTicker())
}

func (m *Model) setSize(width, height int) {
	m.width = width
	m.height = height
	m.help.SetWidth(width)
	if m.authModel != nil {
		m.authModel.SetSize(width, height)
	}
}

func (m *Model) shutdown() {
	if m.player == nil {
		return
	}
	m.player.Destroy(context.Background())
}

func (m *Model) start() error {
	ctx := context.Background()
	var err error
	m.authModel = uiauth.NewModel()
	if m.width != 0 || m.height != 0 {
		m.authModel.SetSize(m.width, m.height)
	}

	if m.player == nil {
		m.player, err = coreplayer.NewPlayer(ctx)
		if err != nil {
			logger.Log.Error().Err(err).Msg("failed to create player")
			return err
		}
		if err := m.player.Start(ctx); err != nil {
			m.player = nil
			return fmt.Errorf("failed to start librespot daemon: %w", err)
		}
	}
	// Route the browser to the daemon's pairing page right after the
	// lazyspotify login so the player is connected in the same browser
	// session instead of asking the user to log in a second time.
	m.authModel.Authenticator().SetPostAuthRedirect(m.player.PendingPairing)

	m.spotifyClient, err = spotify.NewSpotifyClient(ctx, m.authModel.Authenticator())
	if err != nil {
		if spotify.IsAuthError(err) {
			m.authModel.SetState(uiauth.NeedsAuth)
		}
		logger.Log.Error().Err(err).Msg("failed to create spotify client")
		return err
	}

	userID, err := m.spotifyClient.GetUserID(ctx)
	if err != nil {
		if spotify.IsAuthError(err) {
			m.authModel.SetState(uiauth.NeedsAuth)
		}
		return err
	}
	logger.Log.Info().Str("user id", userID).Msg("got user id")

	return nil
}

func (m *Model) waitForPlayerReady() tea.Cmd {
	if m.player == nil {
		return nil
	}
	return func() tea.Msg {
		err := m.player.WaitTillReady()
		if err != nil {
			return playerReadyErrMsg{err: err}
		}
		return playerReadyMsg{}
	}
}

func (m *Model) waitForPlayerEvent() tea.Cmd {
	if m.player == nil {
		return nil
	}
	events := m.player.Events()
	if events == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-events
		if !ok {
			return playerEventsClosedMsg{}
		}
		return playerEventMsg{event: ev}
	}
}

func (m *Model) waitForDaemonRestartFailure() tea.Cmd {
	if m.player == nil {
		return nil
	}
	return func() tea.Msg {
		err := m.player.WaitForDaemonFailure()
		if err != nil {
			return daemonRestartErrMsg{err: err}
		}
		return nil
	}
}

func (m *Model) quitAfterFatalError() tea.Cmd {
	return func() tea.Msg {
		time.Sleep(2 * time.Second)
		return fatalQuitMsg{}
	}
}

func (m *Model) setFatalError(err error) tea.Cmd {
	if err == nil {
		return nil
	}
	m.fatalErr = err
	logger.Log.Error().Err(err).Msg("fatal application error")
	return m.quitAfterFatalError()
}

func (m *Model) showActionError(action string, err error) {
	if err == nil {
		return
	}
	if action == "" {
		action = "Error"
	}
	m.mediaCenter.SetDisplay(fmt.Sprintf("%s: %v", action, err))
}

func (m *Model) applyPlayerEvent(ev models.PlayerEvent) tea.Cmd {
	switch ev.Type {
	case models.EventTypePlaybackReady:
		m.localEventSeq++
		if m.sessionLost {
			return m.recoverSession()
		}
		m.playerReady = true
		return nil
	case models.EventTypeCluster:
		wasLost := m.sessionLost
		m.sessionLost, m.playerReady = false, true
		m.connect.clusterSeq++
		cmd := m.applyCluster(ev.Cluster)
		if wasLost && !m.isRemoteTarget() {
			return tea.Batch(cmd, m.recoverSession())
		}
		return cmd
	case models.EventTypePlaybackError:
		if ev.PlaybackError == nil {
			return nil
		}
		if m.isRemoteTarget() && ev.PlaybackError.Stage != "session" {
			return nil
		}
		m.localEventSeq++
		logger.Log.Warn().
			Str("stage", ev.PlaybackError.Stage).
			Str("kind", ev.PlaybackError.Kind).
			Str("uri", ev.PlaybackError.URI).
			Bool("unplayable", ev.PlaybackError.Unplayable).
			Str("message", ev.PlaybackError.Message).
			Msg("playback error")
		m.playbackErrActive = true
		m.playing = false
		m.mediaCenter.SetDisplay(formatPlaybackError(ev.PlaybackError))
		if ev.PlaybackError.Stage == "session" {
			wasLost := m.sessionLost
			m.sessionLost = true
			m.playerReady = false
			if !wasLost {
				return scheduleSessionPollCmd()
			}
		} else if !m.sessionLost {
			m.playerReady = true
		}
		return nil
	}

	if m.isRemoteTarget() {
		return nil
	}

	m.localEventSeq++
	switch ev.Type {
	case models.EventTypeMetadata:
		if ev.Metadata == nil {
			return nil
		}
		m.sessionLost, m.playerReady, m.playbackErrActive, m.connect.transferring, m.connect.transferReconciling = false, true, false, false, false
		artist := strings.Join(ev.Metadata.ArtistNames, ", ")
		m.songInfo = common.SongInfo{
			Title:    ev.Metadata.Name,
			Artist:   artist,
			Album:    ev.Metadata.AlbumName,
			Position: ev.Metadata.Position,
			Duration: ev.Metadata.Duration,
		}
		m.mediaCenter.SetDisplayFromSong(m.songInfo)
	case models.EventTypePlaying:
		m.sessionLost, m.playerReady, m.playbackErrActive, m.connect.transferring, m.connect.transferReconciling = false, true, false, false, false
		m.playing = true
	case models.EventTypePaused:
		m.connect.transferring, m.connect.transferReconciling = false, false
		m.playing = false
	case models.EventTypeStopped:
		m.playing = false
		m.songInfo.Position = 0
	case models.EventTypeSeek:
		if ev.Seek != nil {
			m.songInfo.Position = ev.Seek.Position
			m.songInfo.Duration = ev.Seek.Duration
		}
	case models.EventTypeVolume:
		if ev.Volume != nil {
			m.volumeInfo.Volume = ev.Volume.Value
			if ev.Volume.Max > 0 {
				m.volumeInfo.Max = ev.Volume.Max
			}
		}
	}
	return nil
}

func (m *Model) markVolumeOverlay() {
	m.volumeOverlayUntil = time.Now().Add(1500 * time.Millisecond)
}

func (m *Model) previewVolume(delta int) {
	maxVolume := m.volumeInfo.Max
	if maxVolume <= 0 {
		maxVolume = 100
	}
	m.volumeInfo.Volume = max(0, min(maxVolume, m.volumeInfo.Volume+delta))
}

func (m *Model) advancePlayback(elapsedMs int) {
	if !m.playing || elapsedMs <= 0 || m.songInfo.Duration <= 0 {
		return
	}
	m.songInfo.Position = min(m.songInfo.Position+elapsedMs, m.songInfo.Duration)
	m.updatePlayerStatus()
}

func (m *Model) updatePlayerStatus() {
	maxVolume := m.volumeInfo.Max
	if maxVolume <= 0 {
		maxVolume = 100
	}
	output := ""
	if m.isRemoteTarget() {
		output = m.connect.target.DisplayName()
	}
	m.mediaCenter.UpdatePlayerStatus(player.Status{
		PlayerReady: m.playerReady,
		Playing:     m.playing,
		Position:    m.songInfo.Position,
		Duration:    m.songInfo.Duration,
		Volume:      m.volumeInfo.Volume,
		MaxVolume:   maxVolume,
		Shuffled:    !m.isRemoteTarget() && m.player.Shuffled(),
		Output:      output,
		Bay:         m.deviceBayState(),
	})
}

func (m *Model) runTransport(action string, fn func(context.Context, *coreplayer.Player, coreplayer.PlaybackTarget) (tea.Msg, error)) tea.Cmd {
	p, gen, target := m.player, m.connect.targetGen, m.connect.target
	return func() tea.Msg {
		if p == nil {
			return transportErrMsg{err: fmt.Errorf("player not ready"), action: action, targetGen: gen}
		}
		ctx, cancel := commandContext(target)
		defer cancel()
		msg, err := fn(ctx, p, target)
		if err != nil {
			return transportErrMsg{err: err, action: action, targetGen: gen}
		}
		return msg
	}
}

func dispatchRemoteWrite(p *coreplayer.Player, target coreplayer.PlaybackTarget, gen uint64, isVolume bool, epoch uint64, val int, action string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := commandContext(target)
		defer cancel()
		req := models.ConnectCommandRequest{Endpoint: "seek_to", Position: int64(val)}
		if isVolume {
			req = models.ConnectCommandRequest{Endpoint: "set_volume", Volume: int32(val)}
		}
		return remoteWriteDoneMsg{isVolume: isVolume, gen: gen, epoch: epoch, action: action, err: p.ConnectCommand(ctx, target, req)}
	}
}

func (m *Model) seekCmd(delta int, action string) tea.Cmd {
	if m.isRemoteTarget() && m.player != nil {
		pos := max(0, m.songInfo.Position+delta)
		if m.songInfo.Duration > 0 && pos > m.songInfo.Duration {
			pos = m.songInfo.Duration
		}
		m.songInfo.Position = pos
		m.updatePlayerStatus()
		if !m.connect.seek.submit(pos) {
			return nil
		}
		return dispatchRemoteWrite(m.player, m.connect.target, m.connect.targetGen, false, m.connect.seekEpoch, pos, action)
	}
	return m.runTransport(action, func(ctx context.Context, p *coreplayer.Player, _ coreplayer.PlaybackTarget) (tea.Msg, error) {
		return nil, p.Seek(ctx, delta, true)
	})
}

func (m *Model) playPauseCmd() tea.Cmd {
	wasPlaying, gen := m.playing, m.connect.targetGen
	m.playbackErrActive = false
	return m.runTransport("Failed to play/pause track", func(ctx context.Context, p *coreplayer.Player, t coreplayer.PlaybackTarget) (tea.Msg, error) {
		if t.IsRemote() {
			ep := "resume"
			if wasPlaying {
				ep = "pause"
			}
			return playPauseOkMsg{playing: !wasPlaying, targetGen: gen}, p.ConnectCommand(ctx, t, models.ConnectCommandRequest{Endpoint: ep})
		}
		return playPauseOkMsg{playing: !wasPlaying, targetGen: gen}, p.PlayPause(ctx)
	})
}

func (m *Model) seekForwardCmd() tea.Cmd {
	return m.seekCmd(utils.GetConfig().Librespot.SeekStepMs, "Failed to seek forward")
}

func (m *Model) seekBackwardCmd() tea.Cmd {
	return m.seekCmd(-utils.GetConfig().Librespot.SeekStepMs, "Failed to seek backward")
}

func (m *Model) nextCmd() tea.Cmd {
	return m.runTransport("Failed to skip to next track", func(ctx context.Context, p *coreplayer.Player, t coreplayer.PlaybackTarget) (tea.Msg, error) {
		if t.IsRemote() {
			return nil, p.ConnectCommand(ctx, t, models.ConnectCommandRequest{Endpoint: "skip_next"})
		}
		return nil, p.Next(ctx)
	})
}

func (m *Model) previousCmd() tea.Cmd {
	return m.runTransport("Failed to skip to previous track", func(ctx context.Context, p *coreplayer.Player, t coreplayer.PlaybackTarget) (tea.Msg, error) {
		if t.IsRemote() {
			return nil, p.ConnectCommand(ctx, t, models.ConnectCommandRequest{Endpoint: "skip_prev"})
		}
		return nil, p.Previous(ctx)
	})
}

func (m *Model) shuffleCmd() tea.Cmd {
	targetShuffle, gen := !m.player.Shuffled(), m.connect.targetGen
	return m.runTransport("Failed to toggle shuffle", func(ctx context.Context, p *coreplayer.Player, t coreplayer.PlaybackTarget) (tea.Msg, error) {
		if t.IsRemote() {
			return nil, coreplayer.ErrRemoteShuffleUnsupported
		}
		return shuffleOkMsg{targetGen: gen}, p.Shuffle(ctx, targetShuffle)
	})
}

func (m *Model) changeVolumeCmd(deltaPercent int, action string) tea.Cmd {
	if m.isRemoteTarget() && m.player != nil {
		vol := max(0, min(coreplayer.MaxRemoteVolume, m.volumeInfo.Volume+calcVolumeDelta(coreplayer.MaxRemoteVolume, deltaPercent)))
		m.volumeInfo = common.VolumeInfo{Volume: vol, Max: coreplayer.MaxRemoteVolume}
		m.markVolumeOverlay()
		m.updatePlayerStatus()
		if !m.connect.volume.submit(vol) {
			return m.mediaCenter.ShowVolume()
		}
		return tea.Batch(m.mediaCenter.ShowVolume(), dispatchRemoteWrite(m.player, m.connect.target, m.connect.targetGen, true, 0, vol, action))
	}
	fallbackMax, gen := m.volumeInfo.Max, m.connect.targetGen
	return m.runTransport(action, func(ctx context.Context, p *coreplayer.Player, _ coreplayer.PlaybackTarget) (tea.Msg, error) {
		vol, err := p.GetVolume(ctx)
		if err != nil {
			return nil, err
		}
		maxV := vol.Max
		if maxV <= 0 {
			maxV = fallbackMax
		}
		if maxV <= 0 {
			maxV = coreplayer.MaxRemoteVolume
		}
		next := max(0, min(maxV, vol.Value+calcVolumeDelta(maxV, deltaPercent)))
		if err := p.SetVolume(ctx, next, false); err != nil {
			return nil, err
		}
		return volumeChangedMsg{volumeInfo: common.VolumeInfo{Volume: next, Max: maxV}, targetGen: gen, showOverlay: true}, nil
	})
}

func (m *Model) incrementVolumeCmd() tea.Cmd {
	return m.changeVolumeCmd(utils.GetConfig().Librespot.VolumeStep, "Failed to increase volume")
}

func (m *Model) decrementVolumeCmd() tea.Cmd {
	return m.changeVolumeCmd(-utils.GetConfig().Librespot.VolumeStep, "Failed to decrease volume")
}

func decodeOffsetCursor(cursor string) int {
	if cursor == "" {
		return 0
	}
	value, err := strconv.Atoi(cursor)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func encodeOffsetCursor(offset int) string {
	if offset < 0 {
		offset = 0
	}
	return strconv.Itoa(offset)
}

func totalPages(totalItems int, pageSize int) int {
	if totalItems <= 0 || pageSize <= 0 {
		return 1
	}
	pages := totalItems / pageSize
	if totalItems%pageSize != 0 {
		pages++
	}
	if pages <= 0 {
		return 1
	}
	return pages
}

func paginationFromOffset(offset, count, total, pageSize int) common.PaginationInfo {
	currentPage := 1
	if pageSize > 0 {
		currentPage = (offset / pageSize) + 1
	}
	hasNext := offset+count < total
	nextCursor := ""
	if hasNext {
		nextCursor = encodeOffsetCursor(offset + pageSize)
	}
	return common.PaginationInfo{
		CurrentPage: currentPage,
		TotalPages:  totalPages(total, pageSize),
		TotalItems:  total,
		HasNext:     hasNext,
		NextCursor:  nextCursor,
	}
}

func paginationFromCursor(page, count, total, pageSize int, nextCursor string) common.PaginationInfo {
	hasNext := nextCursor != "" && count > 0
	if page <= 0 {
		page = 1
	}
	return common.PaginationInfo{
		CurrentPage: page,
		TotalPages:  totalPages(total, pageSize),
		TotalItems:  total,
		HasNext:     hasNext,
		NextCursor:  nextCursor,
	}
}

func calcVolumeDelta(maxVolume, stepPercent int) int {
	return maxVolume * stepPercent / 100
}

func ExitIfRunFails(err error) {
	if err != nil {
		logger.Log.Error().Err(err).Msg("failed to run program")
		os.Exit(1)
	}
}

func IsZenMode() bool {
	return os.Getenv("ZEN_MODE") != ""
}
