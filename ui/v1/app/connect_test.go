package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	coreplayer "github.com/dubeyKartikay/lazyspotify/core/player"
	"github.com/dubeyKartikay/lazyspotify/librespot"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
	uiauth "github.com/dubeyKartikay/lazyspotify/ui/v1/auth"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/common"
)

func newTestAppModel() *Model {
	m := NewModel()
	m.authModel.SetState(uiauth.Authenticated)
	m.player = &coreplayer.Player{}
	m.playerReady = true
	m.setSize(120, 40)
	return m
}

func TestPlaybackErrorHandlingAndSessionRecovery(t *testing.T) {
	cases := []struct {
		ev   *models.PlaybackErrorEventData
		want string
	}{
		{&models.PlaybackErrorEventData{Kind: "restricted", Message: "failed retrieving aes key with code 1"}, "code 1"},
		{&models.PlaybackErrorEventData{Kind: "restricted", Message: "failed retrieving aes key with code 2"}, "code 2"},
		{&models.PlaybackErrorEventData{Stage: "session", Kind: "unavailable"}, "reconnecting"},
		{&models.PlaybackErrorEventData{Kind: "rate_limited"}, "rate-limited"},
		{&models.PlaybackErrorEventData{Message: "boom"}, "boom"},
		{nil, "Playback failed"},
	}
	for _, tc := range cases {
		if got := formatPlaybackError(tc.ev); !strings.Contains(got, tc.want) {
			t.Fatalf("formatPlaybackError(%#v) = %q, want %q", tc.ev, got, tc.want)
		}
	}

	// Failed resume: both event-before-ack and ack-before-event keep playing=false.
	for _, errFirst := range []bool{true, false} {
		m := newTestAppModel()
		errEv := playerEventMsg{event: models.PlayerEvent{Type: models.EventTypePlaybackError, PlaybackError: &models.PlaybackErrorEventData{Stage: "resume", Kind: "restricted", Message: "failed retrieving aes key with code 1"}}}
		ack := playPauseOkMsg{playing: true, targetGen: m.connect.targetGen}
		if errFirst {
			m.Update(errEv)
			m.Update(ack)
		} else {
			m.Update(ack)
			m.Update(errEv)
		}
		if m.playing {
			t.Fatalf("errFirst=%v: playing = true, want false", errFirst)
		}
	}

	// Session loss resists late playTrackOkMsg, then recovers on playback_ready without a cluster event.
	m := newTestAppModel()
	m.playReqID = 2
	m.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypePlaybackError, PlaybackError: &models.PlaybackErrorEventData{Stage: "session"}}})
	m.Update(playTrackOkMsg{reqID: 2, targetGen: m.connect.targetGen})
	if m.playerReady || !m.sessionLost {
		t.Fatalf("after session loss + late ack: ready=%v lost=%v", m.playerReady, m.sessionLost)
	}
	// Stale playTrackErrMsg from earlier reqID is ignored.
	m.playing = true
	m.Update(playTrackErrMsg{reqID: 1, targetGen: m.connect.targetGen, err: errors.New("superseded")})
	if !m.playing {
		t.Fatal("stale playTrackErrMsg cleared playing")
	}
	m.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypePlaybackReady}})
	if !m.playerReady || m.sessionLost || m.playbackErrActive || strings.Contains(m.mediaCenter.View(120, 40), "reconnecting") {
		t.Fatalf("playback_ready did not recover session cleanly: ready=%v lost=%v errActive=%v", m.playerReady, m.sessionLost, m.playbackErrActive)
	}

	// Session loss schedules health polling fallback and recovers via sessionPollResultMsg if playback_ready is missed.
	m2 := newTestAppModel()
	_, pollCmd := m2.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypePlaybackError, PlaybackError: &models.PlaybackErrorEventData{Stage: "session"}}})
	if pollCmd == nil {
		t.Fatal("session loss should schedule health recovery poll")
	}
	m2.Update(sessionPollResultMsg{ready: true})
	if !m2.playerReady || m2.sessionLost || m2.playbackErrActive {
		t.Fatalf("session poll fallback did not recover: ready=%v lost=%v err=%v", m2.playerReady, m2.sessionLost, m2.playbackErrActive)
	}

	// Non-session playback_error ignored while targeting a remote device.
	m.connect.target = coreplayer.PlaybackTarget{DeviceID: "rem", Name: "Speaker"}
	m.playing = true
	m.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypePlaybackError, PlaybackError: &models.PlaybackErrorEventData{Stage: "load", Kind: "restricted", Message: "aes key"}}})
	if !m.playing {
		t.Fatal("remote target should ignore local load playback_error")
	}
}

func TestPatchBayNavigationCoexistenceAndClusterSync(t *testing.T) {
	m := newTestAppModel()
	devs := []models.ConnectDevice{
		{ID: "off", Name: "Old Phone", IsOffline: true},
		{ID: "rem", Name: "Soloist", Type: "speaker", Volume: 32768, CanTransfer: true},
		{ID: "self", Name: "lazyspotify", Type: "computer", IsSelf: true, CanTransfer: true},
	}
	m.Update(playerEventMsg{event: models.PlayerEvent{
		Type:    models.EventTypeCluster,
		Cluster: &models.ConnectDevicesResponse{ActiveDeviceID: "self", Devices: devs},
	}})

	// Open with d, move to Soloist, keep cursor pinned across reorder, block offline, allow P coexistence.
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if !m.connect.bayOpen {
		t.Fatal("expected patch bay open")
	}
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.connect.devices[m.connect.bayCursor].ID != "rem" {
		t.Fatalf("cursor = %d, want rem", m.connect.bayCursor)
	}
	// System messages still apply while bay is open; transport keys (space) are swallowed.
	m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m.Update(playerEventMsg{event: models.PlayerEvent{
		Type: models.EventTypeCluster,
		Cluster: &models.ConnectDevicesResponse{
			ActiveDeviceID: "self",
			Devices:        append(devs, models.ConnectDevice{ID: "aaa", Name: "AAA Speaker", CanTransfer: true}),
		},
	}})
	if m.connect.devices[m.connect.bayCursor].ID != "rem" {
		t.Fatalf("cursor drifted after reorder: cursor=%d", m.connect.bayCursor)
	}
	// Pressing j onto offline device + Enter refuses selection.
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.connect.bayOpen || !strings.Contains(m.connect.bayErr, "offline") {
		t.Fatalf("offline Enter should keep bay open with error, open=%v err=%q", m.connect.bayOpen, m.connect.bayErr)
	}
	// r refreshes, esc closes, P works from bay, and d works while library is open.
	if cmd := m.handleDeviceBayInput(tea.KeyPressMsg{Code: 'r', Text: "r"}); cmd == nil || !m.connect.bayLoading {
		t.Fatal("expected r to trigger refresh")
	}
	m.Update(connectDevicesMsg{fetchSeq: m.connect.fetchSeq, baseClusterSeq: m.connect.clusterSeq, err: librespot.ErrConnectUnavailable})
	if !strings.Contains(m.connect.bayErr, "press r") {
		t.Fatalf("bayErr = %q, want friendly 404 hint", m.connect.bayErr)
	}
	m.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	if m.connect.bayOpen || !m.mediaCenter.IsOpen() {
		t.Fatalf("P from bay: bayOpen=%v libraryOpen=%v", m.connect.bayOpen, m.mediaCenter.IsOpen())
	}
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if !m.connect.bayOpen || !m.mediaCenter.IsOpen() {
		t.Fatal("d should open patch bay alongside library")
	}
	// Narrow viewport renders patch bay (not hidden behind library) while bay owns input.
	if narrow := m.mediaCenter.View(50, 22); !strings.Contains(narrow, "OUTPUT PATCH BAY") {
		t.Fatalf("narrow viewport hid active patch bay:\n%s", narrow)
	}
	// Below minimum viewport size, patch bay blocks blind Enter/navigation while still allowing esc/d close.
	m.setSize(20, 8)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.connect.bayOpen {
		t.Fatal("Enter should be ignored when viewport is too small to render patch bay")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.connect.bayOpen {
		t.Fatal("esc should still close patch bay when viewport is too small")
	}
	m.setSize(120, 40)

	// Unauthenticated screen blocks P/d from opening library or patch bay behind login.
	unauth := NewModel()
	unauth.authModel.SetState(uiauth.NeedsAuth)
	unauth.Update(tea.KeyPressMsg{Code: 'P', Text: "P"})
	unauth.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if unauth.connect.bayOpen || unauth.mediaCenter.IsOpen() {
		t.Fatal("unauthenticated input should not open patch bay or library")
	}

	// WebSocket cluster initializing empty bay sets cursor and blocks stale GET error.
	empty := newTestAppModel()
	empty.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	staleFetch, staleBase := empty.connect.fetchSeq, empty.connect.clusterSeq
	empty.Update(playerEventMsg{event: models.PlayerEvent{
		Type:    models.EventTypeCluster,
		Cluster: &models.ConnectDevicesResponse{ActiveDeviceID: "self", Devices: devs},
	}})
	if empty.connect.bayCursor < 0 {
		t.Fatal("first WebSocket cluster should initialize bay cursor")
	}
	empty.Update(connectDevicesMsg{fetchSeq: staleFetch, baseClusterSeq: staleBase, err: errors.New("stale fail")})
	// Failed scan error clears when a subsequent WebSocket cluster populates devices.
	empty.connect.bayErr = "Load failed: timeout"
	empty.Update(playerEventMsg{event: models.PlayerEvent{
		Type:    models.EventTypeCluster,
		Cluster: &models.ConnectDevicesResponse{ActiveDeviceID: "self", Devices: devs},
	}})
	if empty.connect.bayErr != "" {
		t.Fatalf("subsequent WebSocket cluster did not clear prior bayErr: %q", empty.connect.bayErr)
	}
}

func TestRemoteTransferMetadataCoalescingAndStaleGuards(t *testing.T) {
	m := newTestAppModel()
	m.connect.lastCluster = &models.ConnectDevicesResponse{ActiveDeviceID: "self"}
	dev := models.ConnectDevice{ID: "rem", Name: "MacBook", Volume: 32768, CanTransfer: true}
	if cmd := m.selectConnectDevice(dev); cmd == nil || !m.connect.transferring {
		t.Fatal("expected transfer to start")
	}
	// Transferring blocks transport keys and play-track requests.
	if _, handled := m.handleTransportInput(tea.KeyPressMsg{Code: 'n', Text: "n"}, nil); !handled {
		t.Fatal("expected transport key gated during transfer")
	}
	m.handlePlayTrackRequest(common.MediaRequest{Kind: common.PlayTrack, EntityURI: "spotify:track:x"})
	if m.playReqID != 0 {
		t.Fatal("expected play request gated during transfer")
	}
	// HTTP 200 transfer ack keeps gate until confirmed active or reconciliation refresh completes.
	if _, cmd := m.Update(deviceTransferMsg{gen: m.connect.targetGen, name: "MacBook"}); !m.connect.transferring || cmd == nil {
		t.Fatal("transfer HTTP 200 should keep transferring gate and schedule confirm timer")
	}
	// Timeout triggers reconciliation refresh while keeping gate until refresh returns; failed refresh releases gate and clears "Transferring...".
	if _, cmd := m.Update(deviceTransferTimeoutMsg{gen: m.connect.targetGen}); !m.connect.transferring || !m.connect.transferReconciling || cmd == nil {
		t.Fatal("transfer timeout should keep gate while reconciling via refresh")
	}
	m.Update(connectDevicesMsg{fetchSeq: m.connect.fetchSeq, baseClusterSeq: m.connect.clusterSeq, err: errors.New("net")})
	if m.connect.transferring || strings.Contains(m.mediaCenter.View(120, 40), "Transferring to") {
		t.Fatalf("failed reconciliation refresh left transferring=%v or stale Transferring display", m.connect.transferring)
	}
	// Local stopped event from source must not prematurely clear transferring gate.
	localM := newTestAppModel()
	localM.connect.transferring = true
	localM.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypeStopped, Stopped: &models.StoppedEventData{}}})
	if !localM.connect.transferring {
		t.Fatal("local stopped event should not clear transferring gate")
	}
	// Stale transfer error ignored; matching failure clears transferring.
	m.connect.transferring = true
	m.Update(deviceTransferMsg{gen: m.connect.targetGen - 1, name: "Old", err: errors.New("stale")})
	if !m.connect.transferring {
		t.Fatal("stale transfer msg cleared transferring")
	}
	m.Update(deviceTransferMsg{gen: m.connect.targetGen, name: "MacBook", err: errors.New("502")})
	if m.connect.transferring {
		t.Fatal("transferring should clear after failure")
	}

	// Cluster with empty track_name updates playing/duration; remoteTrackMetaMsg fills & caches title+duration.
	cluster := &models.ConnectDevicesResponse{
		ActiveDeviceID: "rem",
		Devices:        []models.ConnectDevice{dev},
		NowPlaying:     &models.ConnectNowPlaying{TrackURI: "spotify:track:abc", Playing: true, Position: 10000, Duration: 200000},
	}
	m.Update(playerEventMsg{event: models.PlayerEvent{Type: models.EventTypeCluster, Cluster: cluster}})
	if !m.playing || m.songInfo.Duration != 200000 {
		t.Fatalf("cluster did not sync playback: playing=%v song=%#v", m.playing, m.songInfo)
	}
	// Failed metadata lookup clears in-flight and schedules a retry tick.
	m.connect.metaFetchingURI = "spotify:track:abc"
	if _, retryCmd := m.Update(remoteTrackMetaMsg{uri: "spotify:track:abc", err: errors.New("net")}); retryCmd == nil || m.connect.metaFetchingURI != "" || m.connect.metaFailedURI != "spotify:track:abc" {
		t.Fatalf("failed metadata should clear fetching and schedule retry: cmd=%v fetching=%q failed=%q", retryCmd != nil, m.connect.metaFetchingURI, m.connect.metaFailedURI)
	}
	m.connect.metaFailedAt = time.Now().Add(-metaRetryCooldown - time.Second)
	m.Update(remoteTrackMetaMsg{uri: "spotify:track:abc", song: common.SongInfo{Title: "No Such Thing", Artist: "John Mayer", Duration: 231000}})
	if m.songInfo.Title != "No Such Thing" || m.connect.trackMeta["spotify:track:abc"].Duration != 231000 {
		t.Fatalf("remoteTrackMetaMsg did not update/cache song: %#v", m.songInfo)
	}
	// Later cluster with zero duration preserves cached duration.
	m.applyCluster(&models.ConnectDevicesResponse{
		ActiveDeviceID: "rem",
		Devices:        []models.ConnectDevice{dev},
		NowPlaying:     &models.ConnectNowPlaying{TrackURI: "spotify:track:abc", Playing: true, Position: 12000},
	})
	if m.songInfo.Duration != 231000 {
		t.Fatalf("zero-duration cluster wiped cached duration: got %d", m.songInfo.Duration)
	}

	// Stale GET response older than WebSocket cluster is discarded.
	oldFetch := m.connect.fetchSeq + 1
	m.connect.fetchSeq = oldFetch
	m.Update(connectDevicesMsg{
		fetchSeq: oldFetch, baseClusterSeq: m.connect.clusterSeq - 1,
		cluster: &models.ConnectDevicesResponse{Devices: []models.ConnectDevice{{ID: "rem", IsOffline: true}}},
	})
	if !m.playing {
		t.Fatal("stale GET rolled back newer WebSocket cluster")
	}

	// Coalesced remote seek keeps optimistic position across cluster events and rolls back on final error.
	seekEpoch := m.connect.seekEpoch
	if cmd := m.seekCmd(5000, "Seek"); cmd == nil {
		t.Fatal("first remote seek should dispatch")
	}
	if cmd := m.seekCmd(5000, "Seek"); cmd != nil || m.songInfo.Position != 22000 {
		t.Fatalf("second seek should coalesce at 22000, got cmd=%v pos=%d", cmd != nil, m.songInfo.Position)
	}
	m.applyCluster(cluster)
	if m.songInfo.Position != 22000 {
		t.Fatalf("cluster overwrote in-flight seek position: %d", m.songInfo.Position)
	}
	// Stale write completion from old target ignored.
	m.Update(remoteWriteDoneMsg{gen: m.connect.targetGen - 1, epoch: seekEpoch, err: errors.New("old")})
	if !m.connect.seek.busy {
		t.Fatal("stale remoteWriteDoneMsg cleared seek coalescer")
	}
	// First done dispatches queued write; second done errors and rolls back to cluster position (10000).
	if _, next := m.Update(remoteWriteDoneMsg{gen: m.connect.targetGen, epoch: seekEpoch, action: "Seek"}); next == nil {
		t.Fatal("expected queued seek to dispatch")
	}
	m.Update(remoteWriteDoneMsg{gen: m.connect.targetGen, epoch: seekEpoch, action: "Seek", err: errors.New("502")})
	if m.songInfo.Position != 10000 {
		t.Fatalf("final seek error did not roll back position: got %d, want 10000", m.songInfo.Position)
	}

	// Track change A -> B -> A increments seekEpoch so original A's completion cannot affect replayed A.
	oldEpoch := m.connect.seekEpoch
	m.seekCmd(5000, "Seek")
	m.applyCluster(&models.ConnectDevicesResponse{
		ActiveDeviceID: "rem", Devices: []models.ConnectDevice{dev},
		NowPlaying: &models.ConnectNowPlaying{TrackURI: "spotify:track:next", TrackName: "Next", Playing: true, Position: 1000, Duration: 180000},
	})
	m.applyCluster(cluster)
	m.seekCmd(5000, "Seek")
	m.seekCmd(5000, "Seek")
	if _, next := m.Update(remoteWriteDoneMsg{gen: m.connect.targetGen, epoch: oldEpoch, action: "Seek", err: errors.New("stale")}); next != nil || m.songInfo.Position != 20000 {
		t.Fatalf("stale A1 seek affected replayed A2: next=%v pos=%d", next != nil, m.songInfo.Position)
	}

	// Switching back to an already-playing local deck restores local playback via localStatusMsg,
	// while rejecting stale status responses older than newer local events.
	self := models.ConnectDevice{ID: "self", Name: "lazyspotify", IsSelf: true, CanTransfer: true}
	m.connect.lastCluster = &models.ConnectDevicesResponse{ActiveDeviceID: "self", Devices: []models.ConnectDevice{self, dev}}
	if cmd := m.selectConnectDevice(self); cmd == nil || m.connect.transferring {
		t.Fatalf("switching to already-active local deck should fetch status without transfer: cmd=%v transferring=%v", cmd != nil, m.connect.transferring)
	}
	m.Update(localStatusMsg{
		gen: m.connect.targetGen, baseLocalSeq: m.localEventSeq - 1,
		status: &models.StatusResponse{Track: &models.MetadataEventData{Name: "Stale Song"}},
	})
	if m.songInfo.Title == "Stale Song" {
		t.Fatal("stale localStatusMsg overwrote newer local state")
	}
	m.Update(localStatusMsg{
		gen: m.connect.targetGen, baseLocalSeq: m.localEventSeq,
		status: &models.StatusResponse{
			Volume: 30000, VolumeSteps: 65535, ShuffleContext: true,
			Track: &models.MetadataEventData{Name: "Local Song", ArtistNames: []string{"Artist"}, Position: 7000, Duration: 120000},
		},
	})
	if !m.playing || m.songInfo.Title != "Local Song" || m.volumeInfo.Volume != 30000 || !m.player.Shuffled() {
		t.Fatalf("localStatusMsg did not restore local deck: playing=%v song=%#v vol=%#v shuf=%v", m.playing, m.songInfo, m.volumeInfo, m.player.Shuffled())
	}
}
