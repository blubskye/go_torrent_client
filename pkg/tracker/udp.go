package tracker

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"time"
)

const (
	// UDP protocol constants (BEP-15)
	udpConnectRequest  = 0
	udpAnnounceRequest = 1
	udpScrapeRequest   = 2
	udpErrorResponse   = 3

	// Magic connection ID for initial connect
	udpConnectionMagic = 0x41727101980

	// Connection ID timeout (45 seconds as per spec)
	udpConnectionTimeout = 45 * time.Second
)

// UDPTracker implements the UDP tracker protocol (BEP-15).
type UDPTracker struct {
	url          string
	config       Config
	conn         *net.UDPConn
	addr         *net.UDPAddr
	connectionID uint64
	connectedAt  time.Time
}

// NewUDPTracker creates a new UDP tracker client.
func NewUDPTracker(trackerURL string, cfg Config) (*UDPTracker, error) {
	u, err := url.Parse(trackerURL)
	if err != nil {
		return nil, err
	}

	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}

	addr, err := net.ResolveUDPAddr("udp", host)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve UDP address: %w", err)
	}

	return &UDPTracker{
		url:    trackerURL,
		config: cfg,
		addr:   addr,
	}, nil
}

// connect establishes a connection with the tracker.
func (t *UDPTracker) connect() error {
	// Check if we have a valid connection
	if t.conn != nil && time.Since(t.connectedAt) < udpConnectionTimeout {
		return nil
	}

	// Close existing connection
	if t.conn != nil {
		t.conn.Close()
	}

	// Create new UDP connection
	conn, err := net.DialUDP("udp", nil, t.addr)
	if err != nil {
		return fmt.Errorf("failed to dial UDP: %w", err)
	}
	t.conn = conn

	// Build connect request
	transactionID := rand.Uint32()
	req := make([]byte, 16)
	binary.BigEndian.PutUint64(req[0:8], udpConnectionMagic)
	binary.BigEndian.PutUint32(req[8:12], udpConnectRequest)
	binary.BigEndian.PutUint32(req[12:16], transactionID)

	// Send with retries
	resp, err := t.sendWithRetry(req, 16)
	if err != nil {
		return fmt.Errorf("connect failed: %w", err)
	}

	// Parse connect response
	if len(resp) < 16 {
		return errors.New("connect response too short")
	}

	action := binary.BigEndian.Uint32(resp[0:4])
	respTransactionID := binary.BigEndian.Uint32(resp[4:8])

	if action == udpErrorResponse {
		return fmt.Errorf("%w: %s", ErrTrackerError, string(resp[8:]))
	}
	if action != udpConnectRequest {
		return fmt.Errorf("unexpected action in connect response: %d", action)
	}
	if respTransactionID != transactionID {
		return errors.New("transaction ID mismatch")
	}

	t.connectionID = binary.BigEndian.Uint64(resp[8:16])
	t.connectedAt = time.Now()

	return nil
}

// Announce sends an announce request to the tracker.
func (t *UDPTracker) Announce(req AnnounceRequest) (*AnnounceResponse, error) {
	if err := t.connect(); err != nil {
		return nil, err
	}

	transactionID := rand.Uint32()

	// Build announce request (98 bytes)
	buf := make([]byte, 98)
	binary.BigEndian.PutUint64(buf[0:8], t.connectionID)
	binary.BigEndian.PutUint32(buf[8:12], udpAnnounceRequest)
	binary.BigEndian.PutUint32(buf[12:16], transactionID)
	copy(buf[16:36], req.InfoHash[:])
	copy(buf[36:56], req.PeerID[:])
	binary.BigEndian.PutUint64(buf[56:64], uint64(req.Downloaded))
	binary.BigEndian.PutUint64(buf[64:72], uint64(req.Left))
	binary.BigEndian.PutUint64(buf[72:80], uint64(req.Uploaded))

	// Event: 0=none, 1=completed, 2=started, 3=stopped
	var event uint32
	switch req.Event {
	case EventCompleted:
		event = 1
	case EventStarted:
		event = 2
	case EventStopped:
		event = 3
	}
	binary.BigEndian.PutUint32(buf[80:84], event)

	// IP address (0 = use sender's IP)
	binary.BigEndian.PutUint32(buf[84:88], 0)

	// Key (random identifier for this session)
	binary.BigEndian.PutUint32(buf[88:92], rand.Uint32())

	// NumWant
	numWant := req.NumWant
	if numWant == 0 {
		numWant = t.config.NumWant
	}
	binary.BigEndian.PutUint32(buf[92:96], uint32(numWant))

	// Port
	binary.BigEndian.PutUint16(buf[96:98], req.Port)

	// Send request
	resp, err := t.sendWithRetry(buf, 20) // Minimum response is 20 bytes
	if err != nil {
		return nil, fmt.Errorf("announce failed: %w", err)
	}

	return parseUDPAnnounceResponse(resp, transactionID)
}

func parseUDPAnnounceResponse(data []byte, expectedTxID uint32) (*AnnounceResponse, error) {
	if len(data) < 20 {
		return nil, errors.New("announce response too short")
	}

	action := binary.BigEndian.Uint32(data[0:4])
	transactionID := binary.BigEndian.Uint32(data[4:8])

	if action == udpErrorResponse {
		return nil, fmt.Errorf("%w: %s", ErrTrackerError, string(data[8:]))
	}
	if action != udpAnnounceRequest {
		return nil, fmt.Errorf("unexpected action: %d", action)
	}
	if transactionID != expectedTxID {
		return nil, errors.New("transaction ID mismatch")
	}

	resp := &AnnounceResponse{
		Interval: int(binary.BigEndian.Uint32(data[8:12])),
		Leechers: int(binary.BigEndian.Uint32(data[12:16])),
		Seeders:  int(binary.BigEndian.Uint32(data[16:20])),
	}

	// Parse peers (6 bytes each: 4 IP + 2 port)
	peersData := data[20:]
	numPeers := len(peersData) / 6
	resp.Peers = make([]Peer, numPeers)

	for i := 0; i < numPeers; i++ {
		offset := i * 6
		resp.Peers[i] = Peer{
			IP:   net.IP(peersData[offset : offset+4]),
			Port: binary.BigEndian.Uint16(peersData[offset+4 : offset+6]),
		}
	}

	return resp, nil
}

// Scrape sends a scrape request to get torrent statistics.
func (t *UDPTracker) Scrape(infoHashes [][20]byte) ([]ScrapeInfo, error) {
	if len(infoHashes) == 0 {
		return nil, errors.New("no info hashes provided")
	}

	if err := t.connect(); err != nil {
		return nil, err
	}

	transactionID := rand.Uint32()

	// Build scrape request (16 + 20*n bytes)
	buf := make([]byte, 16+20*len(infoHashes))
	binary.BigEndian.PutUint64(buf[0:8], t.connectionID)
	binary.BigEndian.PutUint32(buf[8:12], udpScrapeRequest)
	binary.BigEndian.PutUint32(buf[12:16], transactionID)

	for i, hash := range infoHashes {
		copy(buf[16+i*20:16+(i+1)*20], hash[:])
	}

	// Send request
	expectedLen := 8 + 12*len(infoHashes)
	resp, err := t.sendWithRetry(buf, expectedLen)
	if err != nil {
		return nil, fmt.Errorf("scrape failed: %w", err)
	}

	return parseUDPScrapeResponse(resp, transactionID, infoHashes)
}

func parseUDPScrapeResponse(data []byte, expectedTxID uint32, infoHashes [][20]byte) ([]ScrapeInfo, error) {
	if len(data) < 8 {
		return nil, errors.New("scrape response too short")
	}

	action := binary.BigEndian.Uint32(data[0:4])
	transactionID := binary.BigEndian.Uint32(data[4:8])

	if action == udpErrorResponse {
		return nil, fmt.Errorf("%w: %s", ErrTrackerError, string(data[8:]))
	}
	if action != udpScrapeRequest {
		return nil, fmt.Errorf("unexpected action: %d", action)
	}
	if transactionID != expectedTxID {
		return nil, errors.New("transaction ID mismatch")
	}

	// Parse scrape data (12 bytes per torrent: 4 seeders + 4 completed + 4 leechers)
	scrapeData := data[8:]
	results := make([]ScrapeInfo, len(infoHashes))

	for i := range infoHashes {
		results[i].InfoHash = infoHashes[i]
		if i*12+12 <= len(scrapeData) {
			offset := i * 12
			results[i].Seeders = int(binary.BigEndian.Uint32(scrapeData[offset : offset+4]))
			results[i].Completed = int(binary.BigEndian.Uint32(scrapeData[offset+4 : offset+8]))
			results[i].Leechers = int(binary.BigEndian.Uint32(scrapeData[offset+8 : offset+12]))
		}
	}

	return results, nil
}

// sendWithRetry sends a UDP packet with exponential backoff retry.
func (t *UDPTracker) sendWithRetry(data []byte, minResponseLen int) ([]byte, error) {
	timeout := t.config.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}

	// Retry with exponential backoff (15s, 30s, 60s, ...)
	maxRetries := 3
	for attempt := 0; attempt < maxRetries; attempt++ {
		attemptTimeout := timeout * time.Duration(1<<attempt)
		if attemptTimeout > 60*time.Second {
			attemptTimeout = 60 * time.Second
		}

		t.conn.SetDeadline(time.Now().Add(attemptTimeout))

		_, err := t.conn.Write(data)
		if err != nil {
			continue
		}

		resp := make([]byte, 2048)
		n, err := t.conn.Read(resp)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			return nil, err
		}

		if n >= minResponseLen {
			return resp[:n], nil
		}
	}

	return nil, ErrTimeout
}

// Close closes the UDP tracker connection.
func (t *UDPTracker) Close() error {
	if t.conn != nil {
		return t.conn.Close()
	}
	return nil
}
