package models

import "encoding/json"

type HealthResponse struct {
	PlaybackReady bool `json:"playback_ready"`
}

type VolumeResponse struct {
	Value int `json:"value"`
	Max   int `json:"max"`
}

type StatusResponse struct {
	Stopped        bool               `json:"stopped"`
	Paused         bool               `json:"paused"`
	ShuffleContext bool               `json:"shuffle_context"`
	Volume         int                `json:"volume"`
	VolumeSteps    int                `json:"volume_steps"`
	Track          *MetadataEventData `json:"track"`
}

type ResolvedTrack struct {
	URI        string            `json:"uri"`
	UID        string            `json:"uid"`
	Name       string            `json:"name"`
	Artists    []string          `json:"artists"`
	Img        string            `json:"img"`
	AlbumName  string            `json:"album_name"`
	DurationMs int               `json:"duration_ms"`
	AlbumURI   string            `json:"album_uri"`
	ArtistURI  string            `json:"artist_uri"`
	Metadata   map[string]string `json:"metadata"`
}

type ResolveTracksResponse struct {
	URI     string          `json:"uri"`
	Offset  int             `json:"offset"`
	Limit   int             `json:"limit"`
	Total   int             `json:"total"`
	HasNext bool            `json:"has_next"`
	Tracks  []ResolvedTrack `json:"tracks"`
}

type EventType string

const (
	EventTypeMetadata EventType = "metadata"
	EventTypePlaying  EventType = "playing"
	EventTypePaused   EventType = "paused"
	EventTypeStopped  EventType = "stopped"
	EventTypeSeek     EventType = "seek"
	EventTypeVolume   EventType = "volume"
)

const (
	EventTypePlaybackReady EventType = "playback_ready"
	EventTypePlaybackError EventType = "playback_error"
	EventTypeCluster       EventType = "cluster"
)

type EventEnvelope struct {
	Type EventType       `json:"type"`
	Data json.RawMessage `json:"data"`
}

type MetadataEventData struct {
	ContextURI    string   `json:"context_uri"`
	URI           string   `json:"uri"`
	Name          string   `json:"name"`
	ArtistNames   []string `json:"artist_names"`
	AlbumName     string   `json:"album_name"`
	AlbumCoverURL *string  `json:"album_cover_url"`
	Position      int      `json:"position"`
	Duration      int      `json:"duration"`
}

type PlayingEventData struct {
	ContextURI string `json:"context_uri"`
	URI        string `json:"uri"`
	Resume     bool   `json:"resume"`
	PlayOrigin string `json:"play_origin"`
}

type PausedEventData struct {
	ContextURI string `json:"context_uri"`
	URI        string `json:"uri"`
	PlayOrigin string `json:"play_origin"`
}

type StoppedEventData struct {
	PlayOrigin string `json:"play_origin"`
}

type SeekEventData struct {
	ContextURI string `json:"context_uri"`
	URI        string `json:"uri"`
	Position   int    `json:"position"`
	Duration   int    `json:"duration"`
	PlayOrigin string `json:"play_origin"`
}

type VolumeEventData struct {
	Value int `json:"value"`
	Max   int `json:"max"`
}

type PlaybackErrorEventData struct {
	ContextURI string `json:"context_uri"`
	URI        string `json:"uri"`
	PlayOrigin string `json:"play_origin"`
	Stage      string `json:"stage"`
	Kind       string `json:"kind"`
	Unplayable bool   `json:"unplayable"`
	Message    string `json:"message"`
}

type ConnectDevice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Volume      int    `json:"volume"`
	IsSelf      bool   `json:"is_self"`
	IsActive    bool   `json:"is_active"`
	IsOffline   bool   `json:"is_offline"`
	CanTransfer bool   `json:"can_transfer"`
}

type ConnectNowPlaying struct {
	ContextURI string `json:"context_uri"`
	TrackURI   string `json:"track_uri"`
	TrackName  string `json:"track_name"`
	ArtistName string `json:"artist_name"`
	AlbumName  string `json:"album_name"`
	Paused     bool   `json:"paused"`
	Playing    bool   `json:"playing"`
	Position   int    `json:"position"`
	Duration   int    `json:"duration"`
}

type ConnectDevicesResponse struct {
	ActiveDeviceID string             `json:"active_device_id"`
	Devices        []ConnectDevice    `json:"devices"`
	NowPlaying     *ConnectNowPlaying `json:"now_playing,omitempty"`
}

type PlayerEvent struct {
	Type          EventType
	Metadata      *MetadataEventData
	Playing       *PlayingEventData
	Paused        *PausedEventData
	Stopped       *StoppedEventData
	Seek          *SeekEventData
	Volume        *VolumeEventData
	PlaybackError *PlaybackErrorEventData
	Cluster       *ConnectDevicesResponse
}
