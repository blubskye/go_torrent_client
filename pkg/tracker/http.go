package tracker

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/blubskye/gotorrentclient/pkg/bencode"
)

// HTTPTracker implements the HTTP tracker protocol (BEP-3).
type HTTPTracker struct {
	url    string
	config Config
	client *http.Client
}

// NewHTTPTracker creates a new HTTP tracker client.
func NewHTTPTracker(trackerURL string, cfg Config) (*HTTPTracker, error) {
	return &HTTPTracker{
		url:    trackerURL,
		config: cfg,
		client: &http.Client{
			Timeout: cfg.Timeout,
		},
	}, nil
}

// Announce sends an announce request to the tracker.
func (t *HTTPTracker) Announce(req AnnounceRequest) (*AnnounceResponse, error) {
	// Build URL with query parameters
	u, err := url.Parse(t.url)
	if err != nil {
		return nil, err
	}

	q := u.Query()
	q.Set("info_hash", string(req.InfoHash[:]))
	q.Set("peer_id", string(req.PeerID[:]))
	q.Set("port", strconv.Itoa(int(req.Port)))
	q.Set("uploaded", strconv.FormatInt(req.Uploaded, 10))
	q.Set("downloaded", strconv.FormatInt(req.Downloaded, 10))
	q.Set("left", strconv.FormatInt(req.Left, 10))

	numWant := req.NumWant
	if numWant == 0 {
		numWant = t.config.NumWant
	}
	q.Set("numwant", strconv.Itoa(numWant))

	if req.Compact {
		q.Set("compact", "1")
	} else {
		q.Set("compact", "0")
	}

	if req.Event != EventNone {
		q.Set("event", string(req.Event))
	}

	u.RawQuery = q.Encode()

	// Create request
	ctx, cancel := context.WithTimeout(context.Background(), t.config.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("User-Agent", t.config.UserAgent)

	// Send request
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("http request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response body
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Parse bencoded response
	return parseHTTPResponse(body)
}

func parseHTTPResponse(data []byte) (*AnnounceResponse, error) {
	decoded, err := bencode.Unmarshal(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResponse, err)
	}

	dict, ok := decoded.(map[string]interface{})
	if !ok {
		return nil, ErrInvalidResponse
	}

	// Check for tracker error
	if failureReason, ok := bencode.GetString(dict, "failure reason"); ok {
		return nil, fmt.Errorf("%w: %s", ErrTrackerError, failureReason)
	}

	resp := &AnnounceResponse{}

	// Parse interval
	if interval, ok := bencode.GetInt(dict, "interval"); ok {
		resp.Interval = int(interval)
	}

	// Parse min interval
	if minInterval, ok := bencode.GetInt(dict, "min interval"); ok {
		resp.MinInterval = int(minInterval)
	}

	// Parse seeders/leechers
	if complete, ok := bencode.GetInt(dict, "complete"); ok {
		resp.Seeders = int(complete)
	}
	if incomplete, ok := bencode.GetInt(dict, "incomplete"); ok {
		resp.Leechers = int(incomplete)
	}

	// Parse warning
	if warning, ok := bencode.GetString(dict, "warning message"); ok {
		resp.Warning = warning
	}

	// Parse tracker ID
	if trackerID, ok := bencode.GetString(dict, "tracker id"); ok {
		resp.TrackerID = trackerID
	}

	// Parse peers - can be compact (binary) or dictionary format
	if peersData, ok := bencode.GetBytes(dict, "peers"); ok {
		// Compact format: 6 bytes per peer (4 IP + 2 port)
		resp.Peers = parseCompactPeers(peersData)
	} else if peersList, ok := bencode.GetList(dict, "peers"); ok {
		// Dictionary format
		resp.Peers = parseDictPeers(peersList)
	}

	// Parse IPv6 peers
	if peers6Data, ok := bencode.GetBytes(dict, "peers6"); ok {
		// Compact IPv6 format: 18 bytes per peer (16 IP + 2 port)
		resp.Peers = append(resp.Peers, parseCompactPeers6(peers6Data)...)
	}

	return resp, nil
}

// parseCompactPeers parses compact peer format (6 bytes per peer).
func parseCompactPeers(data []byte) []Peer {
	const peerSize = 6
	numPeers := len(data) / peerSize
	peers := make([]Peer, 0, numPeers)

	for i := 0; i < numPeers; i++ {
		offset := i * peerSize
		peer := Peer{
			IP:   net.IP(data[offset : offset+4]),
			Port: binary.BigEndian.Uint16(data[offset+4 : offset+6]),
		}
		peers = append(peers, peer)
	}

	return peers
}

// parseCompactPeers6 parses compact IPv6 peer format (18 bytes per peer).
func parseCompactPeers6(data []byte) []Peer {
	const peerSize = 18
	numPeers := len(data) / peerSize
	peers := make([]Peer, 0, numPeers)

	for i := 0; i < numPeers; i++ {
		offset := i * peerSize
		peer := Peer{
			IP:   net.IP(data[offset : offset+16]),
			Port: binary.BigEndian.Uint16(data[offset+16 : offset+18]),
		}
		peers = append(peers, peer)
	}

	return peers
}

// parseDictPeers parses dictionary-format peer list.
func parseDictPeers(list []interface{}) []Peer {
	peers := make([]Peer, 0, len(list))

	for _, item := range list {
		peerDict, ok := item.(map[string]interface{})
		if !ok {
			continue
		}

		peer := Peer{}

		// Parse IP
		if ip, ok := bencode.GetString(peerDict, "ip"); ok {
			peer.IP = net.ParseIP(ip)
			if peer.IP == nil {
				// Try to resolve hostname
				ips, err := net.LookupIP(ip)
				if err == nil && len(ips) > 0 {
					peer.IP = ips[0]
				}
			}
		}

		// Parse port
		if port, ok := bencode.GetInt(peerDict, "port"); ok {
			peer.Port = uint16(port)
		}

		// Parse peer ID (optional)
		if peerID, ok := bencode.GetBytes(peerDict, "peer id"); ok {
			if len(peerID) == 20 {
				copy(peer.ID[:], peerID)
			}
		}

		if peer.IP != nil && peer.Port > 0 {
			peers = append(peers, peer)
		}
	}

	return peers
}

// Scrape sends a scrape request to get torrent statistics.
func (t *HTTPTracker) Scrape(infoHashes [][20]byte) ([]ScrapeInfo, error) {
	// Derive scrape URL from announce URL
	scrapeURL := deriveScrapeURL(t.url)
	if scrapeURL == "" {
		return nil, fmt.Errorf("tracker does not support scrape")
	}

	u, err := url.Parse(scrapeURL)
	if err != nil {
		return nil, err
	}

	// Add info_hash parameters
	q := u.Query()
	for _, hash := range infoHashes {
		q.Add("info_hash", string(hash[:]))
	}
	u.RawQuery = q.Encode()

	// Send request
	ctx, cancel := context.WithTimeout(context.Background(), t.config.Timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("User-Agent", t.config.UserAgent)

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return parseScrapeResponse(body, infoHashes)
}

func parseScrapeResponse(data []byte, infoHashes [][20]byte) ([]ScrapeInfo, error) {
	decoded, err := bencode.Unmarshal(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResponse, err)
	}

	dict, ok := decoded.(map[string]interface{})
	if !ok {
		return nil, ErrInvalidResponse
	}

	// Check for failure
	if failureReason, ok := bencode.GetString(dict, "failure reason"); ok {
		return nil, fmt.Errorf("%w: %s", ErrTrackerError, failureReason)
	}

	files, ok := bencode.GetDict(dict, "files")
	if !ok {
		return nil, fmt.Errorf("%w: missing files dict", ErrInvalidResponse)
	}

	results := make([]ScrapeInfo, 0, len(infoHashes))
	for _, hash := range infoHashes {
		info := ScrapeInfo{InfoHash: hash}

		if torrentData, ok := files[string(hash[:])]; ok {
			torrentDict, ok := torrentData.(map[string]interface{})
			if ok {
				if complete, ok := bencode.GetInt(torrentDict, "complete"); ok {
					info.Seeders = int(complete)
				}
				if incomplete, ok := bencode.GetInt(torrentDict, "incomplete"); ok {
					info.Leechers = int(incomplete)
				}
				if downloaded, ok := bencode.GetInt(torrentDict, "downloaded"); ok {
					info.Completed = int(downloaded)
				}
			}
		}

		results = append(results, info)
	}

	return results, nil
}

// deriveScrapeURL converts an announce URL to a scrape URL.
func deriveScrapeURL(announceURL string) string {
	u, err := url.Parse(announceURL)
	if err != nil {
		return ""
	}

	// Replace "announce" with "scrape" in the path
	path := u.Path
	lastSlash := len(path) - 1
	for lastSlash >= 0 && path[lastSlash] != '/' {
		lastSlash--
	}

	if lastSlash < 0 {
		return ""
	}

	basename := path[lastSlash+1:]
	if len(basename) < 8 || basename[:8] != "announce" {
		return ""
	}

	u.Path = path[:lastSlash+1] + "scrape" + basename[8:]
	return u.String()
}

// Close closes the HTTP tracker client.
func (t *HTTPTracker) Close() error {
	t.client.CloseIdleConnections()
	return nil
}
