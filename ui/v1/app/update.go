package app

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/dubeyKartikay/lazyspotify/core/logger"
	coreplayer "github.com/dubeyKartikay/lazyspotify/core/player"
	"github.com/dubeyKartikay/lazyspotify/core/ticker"
	uiauth "github.com/dubeyKartikay/lazyspotify/ui/v1/auth"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/common"
	"github.com/dubeyKartikay/lazyspotify/ui/v1/player"
)

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {

	if cmd, handled := m.handleShellInput(msg); handled {
		return m, cmd
	}
	if cmd, handled := m.handleSystemMessages(msg); handled {
		return m, cmd
	}
	if m.fatalErr != nil {
		return m, nil
	}
	if m.deviceAuth != nil {
		return m, m.handleDeviceAuthInput(msg)
	}
	if m.authModel != nil && m.authModel.State() < uiauth.Authenticated {
		newModel, cmd := m.authModel.Update(msg)
		m.authModel = newModel.(*uiauth.Model)
		return m, cmd
	}
	if m.connect.bayOpen {
		if keyMsg, isKey := msg.(tea.KeyPressMsg); isKey {
			if m.isViewportTooSmall() {
				if key.Matches(keyMsg, m.keys.Cancel, m.keys.Devices) {
					m.closeDeviceBay()
				}
				return m, nil
			}
			if key.Matches(keyMsg, m.keys.TogglePanel) {
				m.closeDeviceBay()
				return m, m.mediaCenter.Update(msg)
			}
			return m, m.handleDeviceBayInput(keyMsg)
		}
		return m, m.mediaCenter.Update(msg)
	}
	if keyMsg, isKey := msg.(tea.KeyPressMsg); isKey && m.mediaCenter.IsOpen() && !m.mediaCenter.SearchFocused() && key.Matches(keyMsg, m.keys.Devices) {
		return m, m.openDeviceBay()
	}
	centerCmd := m.mediaCenter.Update(msg)

	if m.mediaCenter.IsOpen() {
		return m, centerCmd
	}

	if cmd, handled := m.handleTransportInput(msg, centerCmd); handled {
		return m, cmd
	}
	return m, centerCmd
}

func (m *Model) handleShellInput(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keys.ToggleHelp):
			if m.authModel != nil && m.authModel.State() < uiauth.Authenticated && m.authModel.EnteringCallback() {
				return nil, false
			}
			m.help.ShowAll = !m.help.ShowAll
			return nil, true
		case key.Matches(msg, m.keys.Quit):
			return tea.Quit, true
		}
	case tea.WindowSizeMsg:
		m.setSize(msg.Width, msg.Height)
		return nil, true
	}
	return nil, false
}

func (m *Model) handleSystemMessages(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case deviceAuthMsg:
		if m.playerReady {
			return nil, true
		}
		m.deviceAuth = msg.code
		m.deviceAuthHint = ""
		return m.waitForDeviceAuth(), true
	case deviceAuthCopiedMsg:
		m.deviceAuthHint = "Pairing link copied"
		if msg.err != nil {
			m.deviceAuthHint = "Could not copy; open the link above"
		}
		return nil, true
	case fatalErrMsg:
		return m.setFatalError(msg.err), true
	case fatalQuitMsg:
		return tea.Quit, true
	case uiauth.State:
		if msg == uiauth.Authenticated {
			logger.Log.Info().Msg("authenticated")
			return m.Init(), true
		}
	case ticker.TickFastMsg:
		m.advancePlayback(180)
		m.mediaCenter.TickPlayer(m.playing)
		return ticker.DoTickFast(), true
	case ticker.TickMsg:
		return m.mediaCenter.TickDisplay(), true
	case ticker.TickMsgVolume:
		m.mediaCenter.HideVolume()
		return nil, true
	case ticker.TickClickMsg:
		m.mediaCenter.TickButtons()
		return nil, true
	case common.MediaRequest:
		var startCmd tea.Cmd
		logger.Log.Info().Int("kind", int(msg.Kind)).Str("cursor", msg.Cursor).Int("page", msg.Page).Msg("requesting media")
		if msg.ShowLoading {
			startCmd = m.mediaCenter.StartLoading(msg.PanelKind)
		}
		return tea.Batch(startCmd, m.handleMediaRequest(msg)), true
	case startupCompleteMsg:
		requestCmd := tea.Cmd(func() tea.Msg {
			return common.RootMediaRequestForListKind(common.Playlists, "")
		})
		return tea.Batch(m.waitForPlayerReady(), m.waitForPlayerEvent(), m.waitForDaemonRestartFailure(), m.waitForDeviceAuth(), requestCmd), true
	case playerReadyMsg:
		m.deviceAuth = nil
		m.sessionLost = false
		m.playerReady = true
		m.updatePlayerStatus()
		return m.fetchConnectDevicesCmd(), true
	case connectDevicesMsg:
		if msg.fetchSeq == m.connect.fetchSeq {
			m.connect.bayLoading = false
		}
		reconciling := m.connect.transferReconciling && msg.fetchSeq == m.connect.fetchSeq
		if reconciling {
			m.connect.transferring, m.connect.transferReconciling = false, false
		}
		if msg.fetchSeq < m.connect.fetchSeq || m.connect.clusterSeq > msg.baseClusterSeq {
			m.updatePlayerStatus()
			return nil, true
		}
		if msg.err != nil {
			logger.Log.Warn().Err(msg.err).Msg("failed to load connect devices")
			if m.connect.bayOpen {
				m.connect.bayErr = formatConnectErr(msg.err)
			}
			if reconciling {
				if m.isRemoteTarget() {
					m.mediaCenter.SetDisplay(fmt.Sprintf("Transfer to %s unconfirmed — pick a track or press d", m.connect.target.DisplayName()))
				} else {
					m.mediaCenter.SetDisplay(fmt.Sprintf("Output: %s (local)", m.connect.target.DisplayName()))
				}
			}
			m.updatePlayerStatus()
			return nil, true
		}
		m.connect.bayErr = ""
		clusterCmd := m.applyCluster(msg.cluster)
		if reconciling && !m.isRemoteTarget() {
			m.mediaCenter.SetDisplay(fmt.Sprintf("Output: %s (local)", m.connect.target.DisplayName()))
			clusterCmd = tea.Batch(clusterCmd, m.fetchLocalStatusCmd(m.connect.targetGen))
		}
		m.updatePlayerStatus()
		return clusterCmd, true
	case remoteTrackMetaMsg:
		if m.connect.metaFetchingURI == msg.uri {
			m.connect.metaFetchingURI = ""
		}
		if msg.err != nil {
			m.connect.metaFailedURI, m.connect.metaFailedAt = msg.uri, time.Now()
			logger.Log.Warn().Err(msg.err).Str("uri", msg.uri).Msg("failed fetching remote track metadata")
			if m.isRemoteTarget() && m.connect.trackURI == msg.uri && m.songInfo.Title == "" {
				gen, uri := m.connect.targetGen, msg.uri
				return tea.Tick(metaRetryCooldown, func(time.Time) tea.Msg {
					return remoteTrackMetaRetryMsg{gen: gen, uri: uri}
				}), true
			}
			return nil, true
		}
		if m.connect.metaFailedURI == msg.uri {
			m.connect.metaFailedURI = ""
		}
		m.cacheTrackMeta(msg.uri, msg.song)
		if m.isRemoteTarget() && m.connect.trackURI == msg.uri {
			m.songInfo.Title, m.songInfo.Artist, m.songInfo.Album = msg.song.Title, msg.song.Artist, msg.song.Album
			if m.songInfo.Duration <= 0 {
				m.songInfo.Duration = msg.song.Duration
			}
			m.mediaCenter.SetDisplayFromSong(m.songInfo)
			m.updatePlayerStatus()
		}
		return nil, true
	case remoteTrackMetaRetryMsg:
		if msg.gen != m.connect.targetGen || !m.isRemoteTarget() || m.connect.trackURI != msg.uri || m.songInfo.Title != "" {
			return nil, true
		}
		return m.fetchRemoteTrackMetaCmd(msg.uri), true
	case deviceTransferMsg:
		if msg.gen != m.connect.targetGen {
			return nil, true
		}
		if msg.err != nil {
			m.connect.transferring, m.connect.transferReconciling = false, false
			m.mediaCenter.SetDisplay(fmt.Sprintf("Transfer to %s failed (%v) — pick a track to play", msg.name, msg.err))
			return nil, true
		}
		if !m.connect.transferring {
			return nil, true
		}
		gen := msg.gen
		return tea.Tick(transferConfirmTimeout, func(time.Time) tea.Msg {
			return deviceTransferTimeoutMsg{gen: gen}
		}), true
	case deviceTransferTimeoutMsg:
		if msg.gen != m.connect.targetGen || !m.connect.transferring {
			return nil, true
		}
		if m.player == nil {
			m.connect.transferring, m.connect.transferReconciling = false, false
			return nil, true
		}
		m.connect.transferReconciling = true
		return m.fetchConnectDevicesCmd(), true
	case localStatusMsg:
		if msg.gen != m.connect.targetGen || msg.baseLocalSeq != m.localEventSeq || m.isRemoteTarget() || msg.status == nil {
			return nil, true
		}
		s := msg.status
		m.player.SetShuffled(s.ShuffleContext)
		maxV := s.VolumeSteps
		if maxV <= 0 {
			maxV = coreplayer.MaxRemoteVolume
		}
		m.volumeInfo = common.VolumeInfo{Volume: s.Volume, Max: maxV}
		m.playing = !s.Stopped && !s.Paused
		if s.Track != nil && s.Track.Name != "" {
			m.playbackErrActive = false
			m.songInfo = common.SongInfo{
				Title:    s.Track.Name,
				Artist:   strings.Join(s.Track.ArtistNames, ", "),
				Album:    s.Track.AlbumName,
				Position: s.Track.Position,
				Duration: s.Track.Duration,
			}
			m.mediaCenter.SetDisplayFromSong(m.songInfo)
		}
		m.updatePlayerStatus()
		return nil, true
	case sessionPollMsg:
		if !m.sessionLost {
			return nil, true
		}
		return m.checkSessionRecoveryCmd(), true
	case sessionPollResultMsg:
		if !m.sessionLost {
			return nil, true
		}
		if msg.ready {
			cmd := m.recoverSession()
			m.updatePlayerStatus()
			return cmd, true
		}
		return scheduleSessionPollCmd(), true
	case playerReadyErrMsg:
		return m.setFatalError(fmt.Errorf("librespot daemon did not become ready: %w", msg.err)), true
	case daemonRestartErrMsg:
		err := fmt.Errorf("librespot daemon exited and could not be restarted: %w", msg.err)
		if !m.playerReady {
			err = fmt.Errorf("%w; see daemon.log in the config directory for the full output", err)
		}
		return m.setFatalError(err), true
	case playerEventMsg:
		eventCmd := m.applyPlayerEvent(msg.event)
		m.updatePlayerStatus()
		return tea.Batch(eventCmd, m.waitForPlayerEvent()), true
	case playerEventsClosedMsg:
		logger.Log.Warn().Msg("player events stream closed")
		return nil, true
	case mediaLoadedMsg:
		return m.mediaCenter.SetContent(msg.entities, msg.kind, msg.pagination, msg.request), true
	case mediaLoadErrMsg:
		logger.Log.Error().Err(msg.err).Msg("failed to get user library")
		m.mediaCenter.StartLoading(msg.request.PanelKind)
		return m.mediaCenter.SetStatus(msg.request.PanelKind, "Failed to load library"), true
	case playTrackErrMsg:
		if msg.reqID != m.playReqID || msg.targetGen != m.connect.targetGen {
			return nil, true
		}
		logger.Log.Error().Err(msg.err).Msg("failed to play track")
		if !m.sessionLost {
			m.playerReady = true
		}
		m.playing = false
		m.updatePlayerStatus()
		m.showActionError("Failed to play track", msg.err)
		return m.mediaCenter.SetStatus(msg.panelKind, "Failed to play track"), true
	case playTrackOkMsg:
		if msg.reqID != m.playReqID || msg.targetGen != m.connect.targetGen {
			return nil, true
		}
		if !m.sessionLost {
			m.playerReady = true
		}
		m.updatePlayerStatus()
		if !m.playbackErrActive {
			return m.mediaCenter.SetStatus(msg.panelKind, "Loading..."), true
		}
		return nil, true
	case playPauseOkMsg:
		if msg.targetGen != m.connect.targetGen || m.playbackErrActive {
			return nil, true
		}
		if !msg.playing {
			m.playing = false
			m.updatePlayerStatus()
		}
		return nil, true
	case volumeChangedMsg:
		if msg.targetGen != m.connect.targetGen {
			return nil, true
		}
		m.volumeInfo = msg.volumeInfo
		if msg.showOverlay {
			m.markVolumeOverlay()
		}
		m.updatePlayerStatus()
		if msg.showOverlay {
			return m.mediaCenter.ShowVolume(), true
		}
		return nil, true
	case remoteWriteDoneMsg:
		if msg.gen != m.connect.targetGen || (!msg.isVolume && msg.epoch != m.connect.seekEpoch) {
			return nil, true
		}
		if msg.err != nil {
			logger.Log.Error().Err(msg.err).Str("action", msg.action).Msg("remote write failed")
			m.showActionError(msg.action, msg.err)
		}
		c := &m.connect.seek
		if msg.isVolume {
			c = &m.connect.volume
		}
		if next, ok := c.complete(); ok && m.player != nil {
			return dispatchRemoteWrite(m.player, m.connect.target, m.connect.targetGen, msg.isVolume, msg.epoch, next, msg.action), true
		}
		if msg.err != nil {
			m.rollbackRemoteWrite(msg.isVolume)
		}
		return nil, true
	case shuffleOkMsg:
		if msg.targetGen != m.connect.targetGen {
			return nil, true
		}
		m.localEventSeq++
		m.updatePlayerStatus()
		return nil, true
	case transportErrMsg:
		if msg.targetGen != m.connect.targetGen {
			return nil, true
		}
		logger.Log.Error().Err(msg.err).Str("action", msg.action).Msg("transport action failed")
		m.showActionError(msg.action, msg.err)
		return nil, true
	}
	return nil, false
}

func (m *Model) handleTransportInput(msg tea.Msg, centerCmd tea.Cmd) (tea.Cmd, bool) {
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, false
	}

	if key.Matches(keyMsg, m.keys.Devices) {
		return tea.Batch(m.openDeviceBay(), centerCmd), true
	}

	if m.connect.transferring {
		if key.Matches(keyMsg, m.keys.PlayPause, m.keys.SeekForward, m.keys.SeekBackward, m.keys.NextTrack, m.keys.PrevTrack, m.keys.VolumeDown, m.keys.VolumeUp, m.keys.Shuffle) {
			m.mediaCenter.SetDisplay(fmt.Sprintf("Transferring to %s…", m.connect.target.DisplayName()))
			return centerCmd, true
		}
		return nil, false
	}

	switch {
	case key.Matches(keyMsg, m.keys.PlayPause):
		button := player.PauseButton
		if !m.playing {
			button = player.PlayButton
		}
		return tea.Batch(m.mediaCenter.PressButton(button), m.playPauseCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.SeekForward):
		return tea.Batch(m.mediaCenter.PressButton(player.SeekForwardButton), m.seekForwardCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.SeekBackward):
		return tea.Batch(m.mediaCenter.PressButton(player.SeekBackwardButton), m.seekBackwardCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.NextTrack):
		return tea.Batch(m.mediaCenter.PressButton(player.NextButton), m.nextCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.PrevTrack):
		return tea.Batch(m.mediaCenter.PressButton(player.PreviousButton), m.previousCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.VolumeDown):
		return tea.Batch(m.decrementVolumeCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.VolumeUp):
		return tea.Batch(m.incrementVolumeCmd(), centerCmd), true
	case key.Matches(keyMsg, m.keys.Shuffle):
		return tea.Batch(m.shuffleCmd(), centerCmd), true
	}

	return nil, false
}

func (m *Model) handleMediaRequest(request common.MediaRequest) tea.Cmd {
	if request.Page <= 0 {
		request.Page = 1
	}
	handler, ok := m.requestHandlers[request.Kind]
	if !ok {
		return nil
	}
	return handler(request)
}
