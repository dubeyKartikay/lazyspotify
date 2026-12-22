package models

import (
	"strings"
	"testing"
)

func TestDecodePlayerEventMetadata(t *testing.T) {
	cover := "https://images.spotify.test/cover.jpg"
	raw := `{
		"type": "metadata",
		"data": {
			"context_uri": "spotify:album:album-id",
			"uri": "spotify:track:track-id",
			"name": "Track",
			"artist_names": ["Artist One", "Artist Two"],
			"album_name": "Album",
			"album_cover_url": "` + cover + `",
			"position": 42000,
			"duration": 180000
		}
	}`

	event, err := DecodePlayerEvent([]byte(raw))
	if err != nil {
		t.Fatalf("DecodePlayerEvent(metadata) error = %v, want nil", err)
	}
	if event.Type != EventTypeMetadata {
		t.Fatalf("event.Type = %q, want metadata", event.Type)
	}
	if event.Metadata == nil {
		t.Fatal("event.Metadata = nil, want payload")
	}
	if event.Playing != nil || event.Paused != nil || event.Stopped != nil || event.Seek != nil || event.Volume != nil {
		t.Fatalf("non-metadata payloads should be nil: %#v", event)
	}
	if event.Metadata.ContextURI != "spotify:album:album-id" || event.Metadata.URI != "spotify:track:track-id" {
		t.Fatalf("metadata URIs = %q/%q, want album context and track URI", event.Metadata.ContextURI, event.Metadata.URI)
	}
	if event.Metadata.Name != "Track" || event.Metadata.AlbumName != "Album" {
		t.Fatalf("metadata names = %q/%q, want Track/Album", event.Metadata.Name, event.Metadata.AlbumName)
	}
	if len(event.Metadata.ArtistNames) != 2 || event.Metadata.ArtistNames[0] != "Artist One" || event.Metadata.ArtistNames[1] != "Artist Two" {
		t.Fatalf("metadata artists = %#v, want two artist names", event.Metadata.ArtistNames)
	}
	if event.Metadata.AlbumCoverURL == nil || *event.Metadata.AlbumCoverURL != cover {
		t.Fatalf("metadata cover = %#v, want %q", event.Metadata.AlbumCoverURL, cover)
	}
	if event.Metadata.Position != 42000 || event.Metadata.Duration != 180000 {
		t.Fatalf("metadata position/duration = %d/%d, want 42000/180000", event.Metadata.Position, event.Metadata.Duration)
	}
}

func TestDecodePlayerEventTransportPayloads(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		assert func(t *testing.T, event PlayerEvent)
	}{
		{
			name: "playing",
			raw:  `{"type":"playing","data":{"context_uri":"spotify:playlist:p","uri":"spotify:track:t","resume":true,"play_origin":"lazyspotify"}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Playing == nil {
					t.Fatal("event.Playing = nil, want payload")
				}
				if !event.Playing.Resume || event.Playing.URI != "spotify:track:t" || event.Playing.ContextURI != "spotify:playlist:p" {
					t.Fatalf("event.Playing = %#v, want resume payload for spotify:track:t", event.Playing)
				}
			},
		},
		{
			name: "paused",
			raw:  `{"type":"paused","data":{"context_uri":"spotify:playlist:p","uri":"spotify:track:t","play_origin":"lazyspotify"}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Paused == nil {
					t.Fatal("event.Paused = nil, want payload")
				}
				if event.Paused.URI != "spotify:track:t" || event.Paused.ContextURI != "spotify:playlist:p" {
					t.Fatalf("event.Paused = %#v, want paused payload for spotify:track:t", event.Paused)
				}
			},
		},
		{
			name: "stopped",
			raw:  `{"type":"stopped","data":{"play_origin":"lazyspotify"}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Stopped == nil {
					t.Fatal("event.Stopped = nil, want payload")
				}
				if event.Stopped.PlayOrigin != "lazyspotify" {
					t.Fatalf("event.Stopped.PlayOrigin = %q, want lazyspotify", event.Stopped.PlayOrigin)
				}
			},
		},
		{
			name: "seek",
			raw:  `{"type":"seek","data":{"context_uri":"spotify:playlist:p","uri":"spotify:track:t","position":5000,"duration":180000,"play_origin":"lazyspotify"}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Seek == nil {
					t.Fatal("event.Seek = nil, want payload")
				}
				if event.Seek.Position != 5000 || event.Seek.Duration != 180000 {
					t.Fatalf("event.Seek position/duration = %d/%d, want 5000/180000", event.Seek.Position, event.Seek.Duration)
				}
			},
		},
		{
			name: "volume",
			raw:  `{"type":"volume","data":{"value":32768,"max":65535}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Volume == nil {
					t.Fatal("event.Volume = nil, want payload")
				}
				if event.Volume.Value != 32768 || event.Volume.Max != 65535 {
					t.Fatalf("event.Volume = %#v, want 32768/65535", event.Volume)
				}
			},
		},
		{
			name: "playback_ready",
			raw:  `{"type":"playback_ready","data":null}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Type != EventTypePlaybackReady {
					t.Fatalf("event.Type = %q, want playback_ready", event.Type)
				}
			},
		},
		{
			name: "playback_error",
			raw:  `{"type":"playback_error","data":{"context_uri":"spotify:playlist:p","uri":"spotify:track:t","play_origin":"go-librespot","stage":"load","kind":"restricted","unplayable":true,"message":"failed retrieving aes key with code 1"}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.PlaybackError == nil {
					t.Fatal("event.PlaybackError = nil, want payload")
				}
				if event.PlaybackError.Stage != "load" || event.PlaybackError.Kind != "restricted" || !event.PlaybackError.Unplayable {
					t.Fatalf("event.PlaybackError = %#v, want load/restricted/unplayable", event.PlaybackError)
				}
				if event.PlaybackError.Message != "failed retrieving aes key with code 1" {
					t.Fatalf("event.PlaybackError.Message = %q, want aes key error", event.PlaybackError.Message)
				}
			},
		},
		{
			name: "cluster",
			raw:  `{"type":"cluster","data":{"active_device_id":"remote-1","devices":[{"id":"self-1","name":"lazyspotify","type":"computer","volume":0,"is_self":true,"is_active":false,"is_offline":false,"can_transfer":true},{"id":"remote-1","name":"MacBook","type":"computer","volume":32768,"is_self":false,"is_active":true,"is_offline":false,"can_transfer":true}],"now_playing":{"context_uri":"spotify:playlist:p","track_uri":"spotify:track:t","track_name":"Misty","artist_name":"Tsuyoshi Yamamoto","album_name":"A Shade Of Blue","paused":false,"playing":true,"position":4000,"duration":383653}}}`,
			assert: func(t *testing.T, event PlayerEvent) {
				t.Helper()
				if event.Cluster == nil {
					t.Fatal("event.Cluster = nil, want payload")
				}
				if event.Cluster.ActiveDeviceID != "remote-1" || len(event.Cluster.Devices) != 2 {
					t.Fatalf("event.Cluster = %#v, want active remote-1 with 2 devices", event.Cluster)
				}
				if event.Cluster.NowPlaying == nil || event.Cluster.NowPlaying.TrackName != "Misty" || !event.Cluster.NowPlaying.Playing {
					t.Fatalf("event.Cluster.NowPlaying = %#v, want playing Misty", event.Cluster.NowPlaying)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event, err := DecodePlayerEvent([]byte(tt.raw))
			if err != nil {
				t.Fatalf("DecodePlayerEvent(%s) error = %v, want nil", tt.name, err)
			}
			tt.assert(t, event)
		})
	}
}

func TestDecodePlayerEventRejectsUnsupportedEventType(t *testing.T) {
	_, err := DecodePlayerEvent([]byte(`{"type":"unknown","data":{}}`))
	if err == nil {
		t.Fatal("DecodePlayerEvent() error = nil, want unsupported event error")
	}
	if !strings.Contains(err.Error(), "unsupported event type: unknown") {
		t.Fatalf("DecodePlayerEvent() error = %q, want unsupported event error", err.Error())
	}
}

func TestDecodePlayerEventRejectsMalformedPayload(t *testing.T) {
	_, err := DecodePlayerEvent([]byte(`{"type":"volume","data":{"value":"loud","max":65535}}`))
	if err == nil {
		t.Fatal("DecodePlayerEvent() error = nil, want payload decode error")
	}
}
