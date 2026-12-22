package player

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dubeyKartikay/lazyspotify/core/logger"
	"github.com/dubeyKartikay/lazyspotify/librespot"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

const MaxRemoteVolume = 65535

var ErrRemoteShuffleUnsupported = errors.New("shuffle is not supported for remote Connect devices")

// PlaybackTarget identifies where playback commands are routed. An empty
// DeviceID targets the local go-librespot daemon.
type PlaybackTarget struct {
	DeviceID string
	Name     string
}

func TargetForDevice(dev models.ConnectDevice) PlaybackTarget {
	if dev.IsSelf || dev.ID == "" {
		return PlaybackTarget{Name: dev.Name}
	}
	return PlaybackTarget{DeviceID: dev.ID, Name: dev.Name}
}

func (t PlaybackTarget) IsRemote() bool { return t.DeviceID != "" }

func (t PlaybackTarget) Matches(dev models.ConnectDevice) bool {
	if !t.IsRemote() {
		return dev.IsSelf
	}
	return dev.ID == t.DeviceID
}

func (t PlaybackTarget) DisplayName() string {
	if t.Name != "" {
		return t.Name
	}
	if t.DeviceID != "" {
		return t.DeviceID
	}
	return "lazyspotify"
}

type Player struct {
	librespot *librespot.Librespot
	mu        sync.RWMutex
	shuffled  bool
}

func NewPlayer(ctx context.Context) (*Player, error) {
	l, err := librespot.InitLibrespot(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize librespot: %w", err)
	}
	return &Player{
		librespot: l,
	}, nil
}

func (p *Player) AuthCodes() <-chan *models.DeviceAuth {
	if p == nil || p.librespot == nil {
		return nil
	}
	return p.librespot.AuthCodes
}

// PendingPairing reports the daemon's outstanding device authorization code,
// if any. It backs the post-login browser redirect that pairs the daemon in
// the same browser session as the lazyspotify login.
func (p *Player) PendingPairing() (string, string, bool) {
	l, err := p.requireLibrespot()
	if err != nil {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	code, err := l.Client.GetAuthCode(ctx)
	if err != nil || code == nil {
		return "", "", false
	}
	return code.URL, code.Code, true
}

func (p *Player) requireLibrespot() (*librespot.Librespot, error) {
	if p == nil {
		return nil, fmt.Errorf("player is not initialized")
	}
	if p.librespot == nil {
		return nil, fmt.Errorf("librespot is not initialized")
	}
	return p.librespot, nil
}

func (p *Player) IsPlaybackReady(ctx context.Context) bool {
	l, err := p.requireLibrespot()
	if err != nil {
		return false
	}
	health, err := l.Client.GetHealthContext(ctx)
	return err == nil && health != nil && health.PlaybackReady
}

func (p *Player) GetStatus(ctx context.Context) (*models.StatusResponse, error) {
	l, err := p.requireLibrespot()
	if err != nil {
		return nil, err
	}
	return l.Client.GetStatus(ctx)
}

func (p *Player) SetShuffled(shuffled bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.shuffled = shuffled
	p.mu.Unlock()
}

func (p *Player) GetConnectDevices(ctx context.Context) (*models.ConnectDevicesResponse, error) {
	l, err := p.requireLibrespot()
	if err != nil {
		return nil, err
	}
	return l.Client.GetConnectDevices(ctx)
}

func (p *Player) TransferPlayback(ctx context.Context, deviceID string) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	return l.Client.ConnectTransfer(ctx, deviceID)
}

func (p *Player) ConnectCommand(ctx context.Context, target PlaybackTarget, req models.ConnectCommandRequest) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	req.DeviceID = target.DeviceID
	if req.Endpoint == "seek_to" && req.Position < 0 {
		req.Position = 0
	}
	if req.Endpoint == "set_volume" {
		req.Volume = int32(max(0, min(MaxRemoteVolume, int(req.Volume))))
	}
	if err := l.Client.ConnectCommand(ctx, req); err != nil {
		return fmt.Errorf("%s on %s: %w", req.Endpoint, target.DisplayName(), err)
	}
	return nil
}

func ResolvePlayURIs(uri, contextURI string) (playURI, skipToURI string) {
	if strings.HasPrefix(contextURI, "spotify:playlist:") || strings.HasPrefix(contextURI, "spotify:album:") {
		return contextURI, uri
	}
	return uri, ""
}

func (p *Player) PlayTrack(ctx context.Context, uri string, contextURI string) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	playURI, skipToURI := ResolvePlayURIs(uri, contextURI)

	logger.Log.Info().Str("uri", uri).Str("context_uri", contextURI).Str("play_uri", playURI).Str("skip_to_uri", skipToURI).Msg("playing track")
	res := l.Client.Play(ctx, playURI, skipToURI, false)
	if res >= 400 {
		return fmt.Errorf("failed to play track: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("play response")
	return nil
}

func (p *Player) PlayPause(ctx context.Context) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Msg("pausing track")
	res := l.Client.PlayPause(ctx)
	if res >= 400 {
		return fmt.Errorf("failed to pause track: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("pause response")
	return nil
}

func (p *Player) Seek(ctx context.Context, position int, relative bool) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Int("position", position).Bool("relative", relative).Msg("seeking track")
	res := l.Client.Seek(ctx, position, relative)
	if res >= 400 {
		return fmt.Errorf("failed to seek track: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("seek response")
	return nil
}

func (p *Player) Next(ctx context.Context) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Msg("skipping to next track")
	res := l.Client.Next(ctx)
	if res >= 400 {
		return fmt.Errorf("failed to skip to next track: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("next response")
	return nil
}

func (p *Player) Previous(ctx context.Context) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Msg("skipping to previous track")
	res := l.Client.Previous(ctx)
	if res >= 400 {
		return fmt.Errorf("failed to skip to previous track: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("previous response")
	return nil
}

func (p *Player) Shuffle(ctx context.Context, shuffle bool) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Bool("shuffle", shuffle).Msg("toggling shuffle")
	res := l.Client.Shuffle(ctx, shuffle)
	if res >= 400 {
		return fmt.Errorf("failed to toggle shuffle: daemon returned status %d", res)
	}
	p.mu.Lock()
	p.shuffled = shuffle
	p.mu.Unlock()
	logger.Log.Info().Int("status", res).Msg("shuffle response")
	return nil
}

func (p *Player) Shuffled() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.shuffled
}

func (p *Player) SetVolume(ctx context.Context, volume int, relative bool) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	logger.Log.Info().Int("volume", volume).Bool("relative", relative).Msg("changing volume")
	res := l.Client.SetVolume(ctx, volume, relative)
	if res >= 400 {
		return fmt.Errorf("failed to set volume: daemon returned status %d", res)
	}
	logger.Log.Info().Int("status", res).Msg("volume response")
	return nil
}

func (p *Player) GetVolume(ctx context.Context) (*models.VolumeResponse, error) {
	l, err := p.requireLibrespot()
	if err != nil {
		return nil, err
	}
	return l.Client.GetVolume(ctx)
}

func (p *Player) GetPlaylistTracks(ctx context.Context, uri string, offset int, limit int) (*models.ResolveTracksResponse, error) {
	l, err := p.requireLibrespot()
	if err != nil {
		return nil, err
	}
	return l.Client.ResolvePlaylistTracks(ctx, uri, offset, limit)
}

func (p *Player) Start(ctx context.Context) error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	err = l.Daemon.StartDaemon()
	if err != nil {
		return err
	}
	l.Events.Start()
	return nil
}

func (p *Player) WaitTillReady() error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	return <-l.Ready
}

func (p *Player) WaitForDaemonFailure() error {
	l, err := p.requireLibrespot()
	if err != nil {
		return err
	}
	return <-l.Daemon.RestartFailErrorChannel
}

func (p *Player) Destroy(ctx context.Context) {
	l, err := p.requireLibrespot()
	if err != nil {
		logger.Log.Warn().Err(err).Msg("skipping player shutdown")
		return
	}
	if l.Events != nil {
		l.Events.Close()
	}
	l.StopReadiness()
	l.Daemon.StopDaemon()
}

func (p *Player) Events() <-chan models.PlayerEvent {
	l, err := p.requireLibrespot()
	if err != nil {
		return nil
	}
	return l.EventStream()
}
