package models

type PlayRequest struct {
	Uri       string `json:"uri"`
	SkipToUri string `json:"skip_to_uri"`
	Paused    bool   `json:"paused"`
}

type SeekRequest struct {
	Position int  `json:"position"`
	Relative bool `json:"relative"`
}

type VolumeRequest struct {
	Volume   int  `json:"volume"`
	Relative bool `json:"relative"`
}

type ShuffleRequest struct {
	Shuffle bool `json:"shuffle_context"`
}

// ConnectCommandRequest maps to go-librespot's POST /connect/command payload.
// Position and Volume use omitempty; go-librespot defaults omitted fields to 0.
type ConnectCommandRequest struct {
	DeviceID  string `json:"device_id"`
	Endpoint  string `json:"endpoint"`
	URI       string `json:"uri,omitempty"`
	SkipToURI string `json:"skip_to_uri,omitempty"`
	Position  int64  `json:"position,omitempty"`
	Volume    int32  `json:"volume,omitempty"`
}
