package player

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/dubeyKartikay/lazyspotify/librespot"
	"github.com/dubeyKartikay/lazyspotify/librespot/models"
)

func newTestPlayer(t *testing.T, handler http.Handler) (*Player, func()) {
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

	apiServer := librespot.NewLibrespotApiServer(host, port)
	return &Player{
		librespot: &librespot.Librespot{
			Client: librespot.NewLibrespotApiClient(apiServer),
		},
	}, server.Close
}

func TestPlayTrackUsesContextURIAndSkipToURIForPlaylistPlayback(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/player/play" {
			t.Fatalf("path = %q, want /player/play", r.URL.Path)
		}

		var request models.PlayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("Decode PlayRequest error = %v, want nil", err)
		}
		if request.Uri != "spotify:playlist:playlist-id" {
			t.Fatalf("request.Uri = %q, want spotify:playlist:playlist-id", request.Uri)
		}
		if request.SkipToUri != "spotify:track:track-id" {
			t.Fatalf("request.SkipToUri = %q, want spotify:track:track-id", request.SkipToUri)
		}
		if request.Paused {
			t.Fatal("request.Paused = true, want false")
		}

		w.WriteHeader(http.StatusNoContent)
	})

	player, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	if err := player.PlayTrack(context.Background(), "spotify:track:track-id", "spotify:playlist:playlist-id"); err != nil {
		t.Fatalf("PlayTrack() error = %v, want nil", err)
	}
}

func TestPlayTrackUsesTrackURIWhenContextIsNotAPlayableCollection(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request models.PlayRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("Decode PlayRequest error = %v, want nil", err)
		}
		if request.Uri != "spotify:track:track-id" {
			t.Fatalf("request.Uri = %q, want spotify:track:track-id", request.Uri)
		}
		if request.SkipToUri != "" {
			t.Fatalf("request.SkipToUri = %q, want empty string", request.SkipToUri)
		}

		w.WriteHeader(http.StatusNoContent)
	})

	player, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	if err := player.PlayTrack(context.Background(), "spotify:track:track-id", "spotify:artist:artist-id"); err != nil {
		t.Fatalf("PlayTrack() error = %v, want nil", err)
	}
}

func TestPlayTrackReturnsDaemonStatusErrors(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})

	player, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	if err := player.PlayTrack(context.Background(), "spotify:track:track-id", ""); err == nil {
		t.Fatal("PlayTrack() error = nil, want daemon status error")
	}
}

func TestPendingPairingReportsDaemonDeviceAuthCode(t *testing.T) {
	status := http.StatusOK
	body := `{"url":"https://spotify.com/pair?code=ABC123","code":"ABC123","expires_at":"2026-01-01T00:00:00Z"}`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/code" {
			t.Fatalf("path = %q, want /auth/code", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})

	player, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	url, code, ok := player.PendingPairing()
	if !ok || url != "https://spotify.com/pair?code=ABC123" || code != "ABC123" {
		t.Fatalf("PendingPairing() = %q, %q, %t, want pairing URL and code", url, code, ok)
	}

	status = http.StatusNoContent
	body = ""
	url, code, ok = player.PendingPairing()
	if ok || url != "" || code != "" {
		t.Fatalf("PendingPairing() = %q, %q, %t, want no pending pairing", url, code, ok)
	}
}

func TestShuffleUpdatesCachedStateOnlyAfterSuccessfulDaemonResponse(t *testing.T) {
	var status = http.StatusNoContent
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/player/shuffle_context" {
			t.Fatalf("path = %q, want /player/shuffle_context", r.URL.Path)
		}

		var request models.ShuffleRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("Decode ShuffleRequest error = %v, want nil", err)
		}
		if !request.Shuffle {
			t.Fatal("request.Shuffle = false, want true")
		}

		w.WriteHeader(status)
	})

	player, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	if err := player.Shuffle(context.Background(), true); err != nil {
		t.Fatalf("Shuffle(true) error = %v, want nil", err)
	}
	if !player.Shuffled() {
		t.Fatal("Shuffled() = false, want true after successful shuffle")
	}

	status = http.StatusInternalServerError
	if err := player.Shuffle(context.Background(), true); err == nil {
		t.Fatal("Shuffle(true) error = nil, want daemon status error")
	}
	if !player.Shuffled() {
		t.Fatal("Shuffled() = false, want previous successful state preserved")
	}
}

func TestRemoteConnectCommandsAndTargets(t *testing.T) {
	var cmds []models.ConnectCommandRequest
	var transfers []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/connect/command":
			var req models.ConnectCommandRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode command: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			cmds = append(cmds, req)
		case "/connect/transfer":
			var req map[string]string
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode transfer: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			transfers = append(transfers, req["device_id"])
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("null\n"))
	})

	p, cleanup := newTestPlayer(t, handler)
	defer cleanup()

	remote := models.ConnectDevice{ID: "r1", Name: "Soloist"}
	local := models.ConnectDevice{ID: "s1", Name: "deck", IsSelf: true}
	rt, lt := TargetForDevice(remote), TargetForDevice(local)
	if !rt.IsRemote() || rt.DisplayName() != "Soloist" || !rt.Matches(remote) || rt.Matches(local) {
		t.Fatalf("remote target = %#v", rt)
	}
	if lt.IsRemote() || lt.DisplayName() != "deck" || !lt.Matches(local) || lt.Matches(remote) {
		t.Fatalf("local target = %#v", lt)
	}

	ctx := context.Background()
	if err := p.TransferPlayback(ctx, "r1"); err != nil {
		t.Fatalf("TransferPlayback() = %v", err)
	}
	playURI, skipURI := ResolvePlayURIs("spotify:track:t1", "spotify:playlist:p1")
	for _, req := range []models.ConnectCommandRequest{
		{Endpoint: "play", URI: playURI, SkipToURI: skipURI},
		{Endpoint: "seek_to", Position: -500},
		{Endpoint: "set_volume", Volume: 99999},
	} {
		if err := p.ConnectCommand(ctx, rt, req); err != nil {
			t.Fatalf("ConnectCommand(%s) = %v", req.Endpoint, err)
		}
	}
	if len(transfers) != 1 || transfers[0] != "r1" || len(cmds) != 3 {
		t.Fatalf("transfers=%v cmds=%#v", transfers, cmds)
	}
	if cmds[0].DeviceID != "r1" || cmds[0].URI != "spotify:playlist:p1" || cmds[0].SkipToURI != "spotify:track:t1" || cmds[1].Position != 0 || cmds[2].Volume != MaxRemoteVolume {
		t.Fatalf("unexpected commands: %#v", cmds)
	}
}
