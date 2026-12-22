package librespot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/dubeyKartikay/lazyspotify/core/logger"
	"github.com/dubeyKartikay/lazyspotify/core/utils"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

var (
	ErrNoSession          = errors.New("daemon has no active Spotify session")
	ErrConnectUnavailable = errors.New("connect device list is not ready yet")
)

const (
	healthPath        = "/"
	playPath          = "/player/play"
	playpausePath     = "/player/playpause"
	seekPath          = "/player/seek"
	nextPath          = "/player/next"
	previousPath      = "/player/prev"
	volumePath        = "/player/volume"
	resolveTracksPath = "/resolver/tracks"
	shufflePath       = "/player/shuffle_context"
)

const (
	statusPath          = "/status"
	connectDevicesPath  = "/connect/devices"
	connectTransferPath = "/connect/transfer"
	connectCommandPath  = "/connect/command"
)

type LibrespotApiServer struct {
	host string
	port int
}

type LibrespotApiClient struct {
	server *LibrespotApiServer
	client *http.Client
}

func NewLibrespotApiServer(host string, port int) *LibrespotApiServer {
	return &LibrespotApiServer{
		host: host,
		port: port,
	}
}

func (l *LibrespotApiServer) GetServerUrl() string {
	return fmt.Sprintf("http://%s:%d", l.host, l.port)
}

func NewLibrespotApiClient(server *LibrespotApiServer) *LibrespotApiClient {
	cfg := utils.GetConfig().Librespot
	client := http.Client{
		Timeout: time.Duration(cfg.Timeout) * time.Second,
	}
	return &LibrespotApiClient{
		client: &client,
		server: server,
	}
}

func (l *LibrespotApiClient) GetHealth() (*models.HealthResponse, error) {
	return l.GetHealthContext(context.Background())
}

func (l *LibrespotApiClient) GetHealthContext(ctx context.Context) (*models.HealthResponse, error) {
	url := l.server.GetServerUrl() + healthPath
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	logger.Log.Debug().Str("url", url).Msg("requesting health")
	if err != nil {
		return nil, err
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("daemon health returned HTTP %d", resp.StatusCode)
	}
	resData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	healthRes, err := models.DecodeHealthResponse(resData)
	if err != nil {
		return nil, err
	}
	return &healthRes, nil
}

func (l *LibrespotApiClient) newRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, l.server.GetServerUrl()+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	logger.Log.Debug().Msgf("requesting %+v", req)
	return req, nil
}

func (l *LibrespotApiClient) doRequest(ctx context.Context, method string, path string, body []byte) (*http.Response, error) {
	req, err := l.newRequest(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	cfg := utils.GetConfig().Librespot
	return DoWithRetry(l.client, req, cfg.MaxRetries, time.Duration(cfg.RetryDelay)*time.Millisecond)
}

func (l *LibrespotApiClient) doPostStatus(ctx context.Context, path string, body []byte) int {
	resp, err := l.doRequest(ctx, http.MethodPost, path, body)
	if err != nil {
		logger.Log.Error().Err(err).Str("path", path).Msg("request failed")
		return http.StatusInternalServerError
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func (l *LibrespotApiClient) Play(ctx context.Context, uri string, skip_to_uri string, paused bool) int {
	playRequestJson, err := models.NewPlayRequest(uri, skip_to_uri, paused)
	if err != nil {
		logger.Log.Error().Err(err).Msg("failed to marshal play request")
		return http.StatusInternalServerError
	}

	return l.doPostStatus(ctx, playPath, playRequestJson)
}

func (l *LibrespotApiClient) PlayPause(ctx context.Context) int {
	return l.doPostStatus(ctx, playpausePath, nil)
}

func (l *LibrespotApiClient) Seek(ctx context.Context, position int, relative bool) int {
	seekRequestJSON, err := models.NewSeekRequest(position, relative)
	if err != nil {
		logger.Log.Error().Err(err).Msg("failed to marshal seek request")
		return http.StatusInternalServerError
	}
	return l.doPostStatus(ctx, seekPath, seekRequestJSON)
}

func (l *LibrespotApiClient) Next(ctx context.Context) int {
	return l.doPostStatus(ctx, nextPath, nil)
}

func (l *LibrespotApiClient) Previous(ctx context.Context) int {
	return l.doPostStatus(ctx, previousPath, nil)
}

func (l *LibrespotApiClient) SetVolume(ctx context.Context, volume int, relative bool) int {
	volumeRequestJSON, err := models.NewVolumeRequest(volume, relative)
	if err != nil {
		logger.Log.Error().Err(err).Msg("failed to marshal volume request")
		return http.StatusInternalServerError
	}

	return l.doPostStatus(ctx, volumePath, volumeRequestJSON)
}

func (l *LibrespotApiClient) GetVolume(ctx context.Context) (*models.VolumeResponse, error) {
	resp, err := l.doRequest(ctx, http.MethodGet, volumePath, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("failed to get volume: daemon returned status %d", resp.StatusCode)
	}

	resData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	volumeRes, err := models.DecodeVolumeResponse(resData)
	if err != nil {
		return nil, err
	}

	return &volumeRes, nil
}

func (l *LibrespotApiClient) Shuffle(ctx context.Context, shuffle bool) int {
	shuffleRequestJSON, err := models.NewShuffleRequest(shuffle)
	if err != nil {
		logger.Log.Error().Err(err).Msg("failed to marshal shuffle request")
		return http.StatusInternalServerError
	}
	return l.doPostStatus(ctx, shufflePath, shuffleRequestJSON)
}

// clientForContext lets an explicit caller deadline govern long-running
// daemon calls instead of being truncated by the shorter default HTTP timeout.
func (l *LibrespotApiClient) clientForContext(ctx context.Context) *http.Client {
	if _, ok := ctx.Deadline(); ok && l.client.Timeout > 0 {
		c := *l.client
		c.Timeout = 0
		return &c
	}
	return l.client
}

func (l *LibrespotApiClient) GetStatus(ctx context.Context) (*models.StatusResponse, error) {
	resp, err := l.doRequest(ctx, http.MethodGet, statusPath, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNoContent:
		return nil, ErrNoSession
	case resp.StatusCode >= http.StatusBadRequest:
		return nil, fmt.Errorf("failed to get status: daemon returned status %d", resp.StatusCode)
	}

	var status models.StatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, err
	}
	return &status, nil
}

func (l *LibrespotApiClient) GetConnectDevices(ctx context.Context) (*models.ConnectDevicesResponse, error) {
	req, err := l.newRequest(ctx, http.MethodGet, connectDevicesPath, nil)
	if err != nil {
		return nil, err
	}
	cfg := utils.GetConfig().Librespot
	resp, err := DoWithRetry(l.clientForContext(ctx), req, cfg.MaxRetries, time.Duration(cfg.RetryDelay)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNoContent:
		return nil, ErrNoSession
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrConnectUnavailable
	case resp.StatusCode >= http.StatusBadRequest:
		return nil, fmt.Errorf("failed to get connect devices: daemon returned status %d", resp.StatusCode)
	}

	var devices models.ConnectDevicesResponse
	if err := json.NewDecoder(resp.Body).Decode(&devices); err != nil {
		return nil, err
	}
	return &devices, nil
}

func (l *LibrespotApiClient) ConnectTransfer(ctx context.Context, deviceID string) error {
	return l.postConnect(ctx, connectTransferPath, map[string]string{"device_id": deviceID}, "transfer playback")
}

func (l *LibrespotApiClient) ConnectCommand(ctx context.Context, req models.ConnectCommandRequest) error {
	return l.postConnect(ctx, connectCommandPath, req, "send connect command "+req.Endpoint)
}

func (l *LibrespotApiClient) postConnect(ctx context.Context, path string, payload any, action string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	req, err := l.newRequest(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	resp, err := l.clientForContext(ctx).Do(req)
	if err != nil {
		return fmt.Errorf("failed to %s: %w", action, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNoContent:
		return ErrNoSession
	default:
		return fmt.Errorf("failed to %s: daemon returned status %d", action, resp.StatusCode)
	}
}

func (l *LibrespotApiClient) ResolvePlaylistTracks(ctx context.Context, uri string, offset int, limit int) (*models.ResolveTracksResponse, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 10
	}

	query := url.Values{}
	query.Set("uri", uri)
	query.Set("offset", fmt.Sprintf("%d", offset))
	query.Set("limit", fmt.Sprintf("%d", limit))

	path := resolveTracksPath + "?" + query.Encode()
	resp, err := l.doRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("failed to resolve playlist tracks: daemon returned status %d", resp.StatusCode)
	}

	resData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	resolved, err := models.DecodeResolveTracksResponse(resData)
	if err != nil {
		return nil, err
	}
	if uri != "" && resolved.URI == "" {
		return nil, fmt.Errorf("failed to resolve playlist tracks: daemon endpoint /resolver/tracks is not available on this binary")
	}
	logger.Log.Debug().Any("response", resolved).Msg("resolved playlist tracks")
	return &resolved, nil
}

func DoWithRetry(client *http.Client, req *http.Request, maxRetries int, retryDelay time.Duration) (*http.Response, error) {
	var resp *http.Response
	var err error

	for i := 0; i <= maxRetries; i++ {

		if req.GetBody != nil {
			req.Body, _ = req.GetBody()
		}

		resp, err = client.Do(req)

		if err == nil && resp.StatusCode < 500 {
			return resp, nil
		} else {
			logger.Log.Error().Err(err).Msg("request error")
		}

		if resp != nil {
			logger.Log.Debug().Msgf("%+v", resp)
			resp.Body.Close()
		}

		if i >= maxRetries || req.Context().Err() != nil {
			break
		}

		backoffDuration := time.Duration(math.Pow(2, float64(i))) * retryDelay
		logger.Log.Warn().Dur("backoff", backoffDuration).Msg("request failed, retrying")
		timer := time.NewTimer(backoffDuration)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return resp, fmt.Errorf("request cancelled during retry: %w", req.Context().Err())
		case <-timer.C:
		}
	}

	return resp, fmt.Errorf("request failed after %d retries. Last error: %v", maxRetries, err)
}
