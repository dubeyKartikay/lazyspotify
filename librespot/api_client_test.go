package librespot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

func newTestLibrespotClient(t *testing.T, handler http.Handler) (*LibrespotApiClient, func()) {
	t.Helper()

	server := httptest.NewServer(handler)
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v, want nil", server.URL, err)
	}
	host, rawPort, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatalf("net.SplitHostPort(%q) error = %v, want nil", parsed.Host, err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatalf("strconv.Atoi(%q) error = %v, want nil", rawPort, err)
	}

	return &LibrespotApiClient{
		server: NewLibrespotApiServer(host, port),
		client: server.Client(),
	}, server.Close
}

func TestPlayPostsExpectedJSONBody(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != playPath {
			t.Fatalf("path = %q, want %q", r.URL.Path, playPath)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", got)
		}

		var request models.PlayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("Decode PlayRequest error = %v, want nil", err)
		}
		if request.Uri != "spotify:album:album-id" {
			t.Fatalf("request.Uri = %q, want spotify:album:album-id", request.Uri)
		}
		if request.SkipToUri != "spotify:track:track-id" {
			t.Fatalf("request.SkipToUri = %q, want spotify:track:track-id", request.SkipToUri)
		}
		if request.Paused {
			t.Fatal("request.Paused = true, want false")
		}

		w.WriteHeader(http.StatusAccepted)
	})

	client, cleanup := newTestLibrespotClient(t, handler)
	defer cleanup()

	status := client.Play(context.Background(), "spotify:album:album-id", "spotify:track:track-id", false)
	if status != http.StatusAccepted {
		t.Fatalf("Play() = %d, want %d", status, http.StatusAccepted)
	}
}

func TestResolvePlaylistTracksNormalizesPaginationAndDecodesResponse(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != resolveTracksPath {
			t.Fatalf("path = %q, want %q", r.URL.Path, resolveTracksPath)
		}

		query := r.URL.Query()
		assertQuery(t, query.Get("uri"), "spotify:playlist:playlist-id", "uri")
		assertQuery(t, query.Get("offset"), "0", "offset")
		assertQuery(t, query.Get("limit"), "10", "limit")

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"uri": "spotify:playlist:playlist-id",
			"offset": 0,
			"limit": 10,
			"total": 11,
			"has_next": true,
			"tracks": [{
				"uri": "spotify:track:track-id",
				"uid": "track-id",
				"name": "Track",
				"artists": ["Artist"],
				"album_name": "Album",
				"duration_ms": 180000,
				"album_uri": "spotify:album:album-id",
				"artist_uri": "spotify:artist:artist-id",
				"metadata": {"disc_number": "1"}
			}]
		}`))
	})

	client, cleanup := newTestLibrespotClient(t, handler)
	defer cleanup()

	got, err := client.ResolvePlaylistTracks(context.Background(), "spotify:playlist:playlist-id", -20, 0)
	if err != nil {
		t.Fatalf("ResolvePlaylistTracks() error = %v, want nil", err)
	}
	if got.URI != "spotify:playlist:playlist-id" {
		t.Fatalf("response.URI = %q, want spotify:playlist:playlist-id", got.URI)
	}
	if got.Offset != 0 || got.Limit != 10 || got.Total != 11 || !got.HasNext {
		t.Fatalf("pagination = offset %d limit %d total %d hasNext %t, want 0/10/11/true", got.Offset, got.Limit, got.Total, got.HasNext)
	}
	if len(got.Tracks) != 1 {
		t.Fatalf("len(response.Tracks) = %d, want 1", len(got.Tracks))
	}
	track := got.Tracks[0]
	if track.URI != "spotify:track:track-id" || track.Name != "Track" || track.Metadata["disc_number"] != "1" {
		t.Fatalf("decoded track = %#v, want track-id/Track metadata", track)
	}
}

func TestResolvePlaylistTracksReportsUnavailableResolverEndpoint(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tracks": []}`))
	})

	client, cleanup := newTestLibrespotClient(t, handler)
	defer cleanup()

	got, err := client.ResolvePlaylistTracks(context.Background(), "spotify:playlist:playlist-id", 0, 10)
	if err == nil {
		t.Fatal("ResolvePlaylistTracks() error = nil, want unavailable endpoint error")
	}
	if got != nil {
		t.Fatalf("ResolvePlaylistTracks() response = %#v, want nil", got)
	}
	if !strings.Contains(err.Error(), "not available") {
		t.Fatalf("ResolvePlaylistTracks() error = %q, want unavailable endpoint error", err.Error())
	}
}

func TestGetVolumeRejectsErrorStatusWithoutDecodingBody(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != volumePath {
			t.Fatalf("path = %q, want %q", r.URL.Path, volumePath)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`not-json`))
	})

	client, cleanup := newTestLibrespotClient(t, handler)
	defer cleanup()

	got, err := client.GetVolume(context.Background())
	if err == nil {
		t.Fatal("GetVolume() error = nil, want status error")
	}
	if got != nil {
		t.Fatalf("GetVolume() = %#v, want nil", got)
	}
	if !strings.Contains(err.Error(), "status 400") {
		t.Fatalf("GetVolume() error = %q, want status 400", err.Error())
	}
}

func TestDoWithRetryRetriesServerErrorsAndReplaysRequestBody(t *testing.T) {
	const requestBody = `{"volume":123,"relative":false}`

	var attempts int
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("io.ReadAll(body) error = %v, want nil", err)
		}
		bodies = append(bodies, string(body))

		if attempts == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(requestBody))
	if err != nil {
		t.Fatalf("http.NewRequest() error = %v, want nil", err)
	}

	resp, err := DoWithRetry(server.Client(), req, 1, time.Nanosecond)
	if err != nil {
		t.Fatalf("DoWithRetry() error = %v, want nil", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("response status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if len(bodies) != 2 || bodies[0] != requestBody || bodies[1] != requestBody {
		t.Fatalf("request bodies = %#v, want two copies of %q", bodies, requestBody)
	}
}

func TestDoWithRetryDoesNotRetryClientErrors(t *testing.T) {
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("http.NewRequest() error = %v, want nil", err)
	}

	resp, err := DoWithRetry(server.Client(), req, 3, time.Nanosecond)
	if err != nil {
		t.Fatalf("DoWithRetry() error = %v, want nil for non-retriable client status", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("response status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func assertQuery(t *testing.T, got string, want string, name string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s query = %q, want %q", name, got, want)
	}
}

func TestConnectClientStatusContract(t *testing.T) {
	status, attempts := http.StatusOK, 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		switch r.URL.Path {
		case connectDevicesPath:
			_, _ = w.Write([]byte(`{"active_device_id":"d2","devices":[{"id":"d2","name":"Speaker","is_active":true}],"now_playing":{"track_name":"Song","playing":true}}`))
		case connectTransferPath:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["device_id"] != "d2" {
				t.Errorf("bad transfer body: %v %v", body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("null\n"))
		case connectCommandPath:
			var req models.ConnectCommandRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DeviceID != "d2" || req.Endpoint != "play" || req.URI != "spotify:playlist:p" || req.SkipToURI != "spotify:track:t" {
				t.Errorf("bad command req: %#v %v", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("null\n"))
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client, cleanup := newTestLibrespotClient(t, handler)
	defer cleanup()
	ctx := context.Background()

	got, err := client.GetConnectDevices(ctx)
	if err != nil || got.ActiveDeviceID != "d2" || got.NowPlaying == nil || got.NowPlaying.TrackName != "Song" {
		t.Fatalf("GetConnectDevices(200) = %#v, %v", got, err)
	}
	playReq := models.ConnectCommandRequest{DeviceID: "d2", Endpoint: "play", URI: "spotify:playlist:p", SkipToURI: "spotify:track:t"}
	if err := client.ConnectTransfer(ctx, "d2"); err != nil {
		t.Fatalf("ConnectTransfer(200) = %v", err)
	}
	if err := client.ConnectCommand(ctx, playReq); err != nil {
		t.Fatalf("ConnectCommand(200) = %v", err)
	}

	// 204 = ErrNoSession, 404 = ErrConnectUnavailable on GET, 403 = status error.
	status = http.StatusNoContent
	if _, err := client.GetConnectDevices(ctx); !errors.Is(err, ErrNoSession) {
		t.Fatalf("GetConnectDevices(204) = %v, want ErrNoSession", err)
	}
	if err := client.ConnectCommand(ctx, playReq); !errors.Is(err, ErrNoSession) {
		t.Fatalf("ConnectCommand(204) = %v, want ErrNoSession", err)
	}
	status = http.StatusNotFound
	if _, err := client.GetConnectDevices(ctx); !errors.Is(err, ErrConnectUnavailable) {
		t.Fatalf("GetConnectDevices(404) = %v, want ErrConnectUnavailable", err)
	}
	if err := client.ConnectTransfer(ctx, "d2"); err == nil || !strings.Contains(err.Error(), "status 404") {
		t.Fatalf("ConnectTransfer(404) = %v, want status 404", err)
	}
	status = http.StatusForbidden
	if _, err := client.GetConnectDevices(ctx); err == nil || !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("GetConnectDevices(403) = %v, want status 403", err)
	}

	// 502 remote refusal on Connect POST must NOT retry and must preserve status 502.
	attempts, status = 0, http.StatusBadGateway
	if err := client.ConnectCommand(ctx, playReq); err == nil || !strings.Contains(err.Error(), "status 502") || attempts != 1 {
		t.Fatalf("ConnectCommand(502) err=%v attempts=%d, want status 502 with 1 attempt", err, attempts)
	}

	// Explicit context deadline overrides shorter default http.Client.Timeout.
	client.client.Timeout = 10 * time.Millisecond
	ctxWithDeadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if c := client.clientForContext(ctxWithDeadline); c.Timeout != 0 {
		t.Fatalf("clientForContext(deadline).Timeout = %v, want 0", c.Timeout)
	}

	// Cancelled context stops retries immediately without sleeping through backoff.
	ctxCancelled, cancelNow := context.WithCancel(context.Background())
	var retryAttempts int
	retrySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		retryAttempts++
		cancelNow()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer retrySrv.Close()
	req, _ := http.NewRequestWithContext(ctxCancelled, http.MethodGet, retrySrv.URL, nil)
	start := time.Now()
	if _, err := DoWithRetry(retrySrv.Client(), req, 3, time.Second); err == nil || retryAttempts != 1 || time.Since(start) > 200*time.Millisecond {
		t.Fatalf("DoWithRetry(cancelled) attempts=%d dur=%v err=%v", retryAttempts, time.Since(start), err)
	}
}

func TestGetStatusDecodesPlaybackStateAndNoSession(t *testing.T) {
	status := http.StatusOK
	client, cleanup := newTestLibrespotClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != statusPath {
			t.Errorf("path = %q, want %q", r.URL.Path, statusPath)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_, _ = w.Write([]byte(`{"stopped":false,"paused":false,"shuffle_context":true,"volume":40000,"volume_steps":65535,"track":{"uri":"spotify:track:1","name":"Misty","artist_names":["Tsuyoshi Yamamoto"],"album_name":"A Shade Of Blue","position":5000,"duration":180000}}`))
	}))
	defer cleanup()

	got, err := client.GetStatus(context.Background())
	if err != nil || got.Stopped || got.Paused || !got.ShuffleContext || got.Volume != 40000 || got.Track == nil || got.Track.Name != "Misty" {
		t.Fatalf("GetStatus(200) = %#v, %v", got, err)
	}
	status = http.StatusNoContent
	if _, err := client.GetStatus(context.Background()); !errors.Is(err, ErrNoSession) {
		t.Fatalf("GetStatus(204) = %v, want ErrNoSession", err)
	}
}
