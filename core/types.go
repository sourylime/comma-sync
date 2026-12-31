package main

// Drive describes one recorded drive (route), matching the macOS app's expectations.
type Drive struct {
	Route    string   `json:"route"`
	Stamp    string   `json:"stamp"`    // recording start, YYYY-MM-DD_HH-MM-SS
	Cameras  []string `json:"cameras"`  // friendly labels: road/wide/driver
	HasAudio *bool    `json:"hasAudio"` // nil = unknown (device-only, not probed)
	SizeKB   int64    `json:"sizeKB"`
	Segments int      `json:"segments"`
	Location string   `json:"location"` // "local" (chunks on disk) | "device" | "stitched"
	// Synced means this drive's videos are already in the output folder. It's separate
	// from Location because the two are independent: a drive can still be on the comma
	// AND already be stitched here, and showing only "on comma" made finished work look
	// like work still to do.
	Synced bool `json:"synced"`
	// CameraSizesKB is how much of SizeKB each camera ("road", "wide", "driver") and the
	// microphone track ("audio") take, for drives still on the comma — so the apps can
	// say how much a download of only the chosen cameras will be. Absent when unknown.
	CameraSizesKB map[string]int64 `json:"cameraSizesKB,omitempty"`
	// DeleteSoon marks a drive on the comma that the comma will delete to make room
	// within about an hour of driving: it is nearly full, and it deletes oldest first.
	// An unsynced drive marked so is at risk of never being saved.
	DeleteSoon bool `json:"deleteSoon,omitempty"`
	// Trip is the GPS summary of a synced drive, when a track was made for it.
	Trip *tripSummary `json:"trip,omitempty"`
	// Extras are the extra videos in the drive's folder, by the names of their files: vertical,
	// combined, vr360, driver_180, wide_180, wide_road_180.
	Extras []string `json:"extras,omitempty"`
	// newest is the newest camera file's time on the comma (unix seconds), for the
	// "still recording?" check. Not part of the JSON.
	newest int64
}

// commaStorage is how full the comma's footage storage is, and how much of it the comma
// keeps free by deleting its oldest drives.
type commaStorage struct {
	FreeKB    int64 `json:"freeKB"`
	TotalKB   int64 `json:"totalKB"`
	ReserveKB int64 `json:"reserveKB"` // it deletes oldest drives to keep at least this free
	HourKB    int64 `json:"hourKB"`    // roughly what an hour of driving records
}

// ProgressEvent is the structured stream `sync` will emit (one JSON object per line)
// so GUIs never have to parse human text. Used once sync/restitch are implemented.
type ProgressEvent struct {
	Type     string  `json:"type"` // progress | log | plan | drive | routedone | phasedone | done | error
	Route    string  `json:"route,omitempty"`
	Phase    string  `json:"phase,omitempty"` // download | stitch
	Percent  float64 `json:"percent,omitempty"`
	RateMBps float64 `json:"rateMBps,omitempty"` // live download throughput (smoothed)
	Message  string  `json:"message,omitempty"`
	// Index/Total place a drive within the whole run ("drive 3 of 7"). Only the core can
	// count that — it's the side that lists the comma and filters out what's already
	// synced — so it tells the UIs rather than them guessing. Total also arrives once as
	// a "plan" event, before any work starts, so the count is known from the first second.
	Index int `json:"index,omitempty"`
	Total int `json:"total,omitempty"`
	// DoneBytes/TotalBytes: how far through this drive's download (progress events), or
	// how much the whole run will download (plan events, when the core can tell) — so the
	// apps can show "4.2 of 9.8 GB · about 6 min left".
	DoneBytes  int64 `json:"doneBytes,omitempty"`
	TotalBytes int64 `json:"totalBytes,omitempty"`
}
