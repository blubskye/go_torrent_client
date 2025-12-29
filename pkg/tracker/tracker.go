// Package tracker implements BitTorrent tracker communication (HTTP and UDP).
package tracker

import (
	"errors"
	"net"
	"net/url"
	"time"
)

var (
	ErrInvalidResponse = errors.New("tracker: invalid response")
	ErrTrackerError    = errors.New("tracker: error from tracker")
	ErrTimeout         = errors.New("tracker: request timeout")
	ErrUnsupportedScheme = errors.New("tracker: unsupported URL scheme")
)

// Event represents a tracker announce event.
type Event string

const (
	EventNone      Event = ""
	EventStarted   Event = "started"
	EventCompleted Event = "completed"
	EventStopped   Event = "stopped"
)

// AnnounceRequest contains parameters for a tracker announce.
type AnnounceRequest struct {
	InfoHash   [20]byte // SHA1 hash of the info dictionary
	PeerID     [20]byte // Client's peer ID
	Port       uint16   // Port the client is listening on
	Uploaded   int64    // Total bytes uploaded
	Downloaded int64    // Total bytes downloaded
	Left       int64    // Bytes remaining to download
	Event      Event    // Event type (started, completed, stopped, or empty)
	NumWant    int      // Number of peers wanted (default: 50)
	Compact    bool     // Request compact peer format
}

// AnnounceResponse contains the tracker's response.
type AnnounceResponse struct {
	Interval    int           // Seconds between announces
	MinInterval int           // Minimum announce interval
	Seeders     int           // Number of seeders
	Leechers    int           // Number of leechers
	Peers       []Peer        // List of peers
	Warning     string        // Optional warning message
	TrackerID   string        // Tracker-assigned ID for this session
}

// Peer represents a peer returned by the tracker.
type Peer struct {
	IP   net.IP
	Port uint16
	ID   [20]byte // Only available in non-compact mode
}

// String returns the peer's address as ip:port.
func (p Peer) String() string {
	return net.JoinHostPort(p.IP.String(), string(rune(p.Port)))
}

// Addr returns the peer's TCP address.
func (p Peer) Addr() string {
	return net.JoinHostPort(p.IP.String(), itoa(int(p.Port)))
}

// Tracker is the interface for tracker clients.
type Tracker interface {
	Announce(req AnnounceRequest) (*AnnounceResponse, error)
	Scrape(infoHashes [][20]byte) ([]ScrapeInfo, error)
	Close() error
}

// ScrapeInfo contains statistics for a single torrent.
type ScrapeInfo struct {
	InfoHash   [20]byte
	Seeders    int
	Leechers   int
	Completed  int // Number of times the torrent has been fully downloaded
}

// Config holds tracker client configuration.
type Config struct {
	Timeout     time.Duration
	UserAgent   string
	NumWant     int
}

// DefaultConfig returns default tracker configuration.
func DefaultConfig() Config {
	return Config{
		Timeout:   15 * time.Second,
		UserAgent: "GoTorrent/0.1",
		NumWant:   50,
	}
}

// New creates a tracker client for the given URL.
func New(trackerURL string, cfg Config) (Tracker, error) {
	u, err := url.Parse(trackerURL)
	if err != nil {
		return nil, err
	}

	switch u.Scheme {
	case "http", "https":
		return NewHTTPTracker(trackerURL, cfg)
	case "udp":
		return NewUDPTracker(trackerURL, cfg)
	default:
		return nil, ErrUnsupportedScheme
	}
}

// helper to convert int to string without importing strconv everywhere
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	if n < 0 {
		return "-" + itoa(-n)
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
