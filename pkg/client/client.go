// Package client orchestrates the BitTorrent download process.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blubskye/gotorrentclient/pkg/bitfield"
	"github.com/blubskye/gotorrentclient/pkg/blocklist"
	"github.com/blubskye/gotorrentclient/pkg/metainfo"
	"github.com/blubskye/gotorrentclient/pkg/peer"
	"github.com/blubskye/gotorrentclient/pkg/piece"
	"github.com/blubskye/gotorrentclient/pkg/tracker"
)

var (
	ErrStopped     = errors.New("client: stopped")
	ErrNoPeers     = errors.New("client: no peers available")
	ErrDownloadFailed = errors.New("client: download failed")
)

// State represents the current state of the client.
type State int

const (
	StateStopped State = iota
	StateStarting
	StateDownloading
	StateSeeding
	StateError
)

func (s State) String() string {
	switch s {
	case StateStopped:
		return "Stopped"
	case StateStarting:
		return "Starting"
	case StateDownloading:
		return "Downloading"
	case StateSeeding:
		return "Seeding"
	case StateError:
		return "Error"
	default:
		return "Unknown"
	}
}

// Stats holds download/upload statistics.
type Stats struct {
	Downloaded     int64
	Uploaded       int64
	DownloadSpeed  float64 // bytes per second
	UploadSpeed    float64 // bytes per second
	PeersConnected int
	PeersTotal     int
	PiecesComplete int
	PiecesTotal    int
	Progress       float64 // 0-100
	DHTNodes       int     // Number of DHT nodes
	TrackerStatus  []TrackerStats
}

// TrackerStats holds status for a single tracker.
type TrackerStats struct {
	URL       string
	Status    string // "Working", "Updating", "Error", "Disabled"
	Seeders   int
	Leechers  int
	Peers     int    // Peers received from this tracker
	LastError string
	NextUpdate int   // Seconds until next announce
}

// EncryptionMode defines the encryption policy.
type EncryptionMode int

const (
	EncryptionDisabled  EncryptionMode = iota // No encryption
	EncryptionPreferred                        // Prefer encrypted, allow plaintext
	EncryptionRequired                         // Only encrypted connections
)

func (e EncryptionMode) String() string {
	switch e {
	case EncryptionDisabled:
		return "Disabled"
	case EncryptionPreferred:
		return "Preferred"
	case EncryptionRequired:
		return "Required"
	default:
		return "Unknown"
	}
}

// Config holds client configuration.
type Config struct {
	// Directories
	DownloadDir    string
	ResumeDataPath string // Path to store resume data (bitfield)

	// Network
	Port           uint16
	MaxConnections int

	// Bandwidth limits (bytes per second, 0 = unlimited)
	MaxDownloadRate int64
	MaxUploadRate   int64

	// Protocol features
	EnableDHT bool // Distributed Hash Table (BEP-5)
	EnablePEX bool // Peer Exchange (BEP-11)
	EnableLPD bool // Local Peer Discovery

	// Security
	Encryption    EncryptionMode
	BlocklistPath string // Path to blocklist file
	BlocklistURL  string // URL to download blocklist from

	// Advanced
	PreallocateFiles bool   // Pre-allocate disk space
	VerifyOnStart    bool   // Verify existing data on start
	SeedRatioLimit   float64 // Stop seeding after reaching this ratio (0 = unlimited)
	SeedTimeLimit    int     // Stop seeding after this many minutes (0 = unlimited)
}

// DefaultConfig returns default client configuration.
func DefaultConfig() Config {
	return Config{
		DownloadDir:      ".",
		Port:             6881,
		MaxConnections:   50,
		MaxDownloadRate:  0,
		MaxUploadRate:    0,
		EnableDHT:        true,
		EnablePEX:        true,
		EnableLPD:        true,
		Encryption:       EncryptionPreferred,
		PreallocateFiles: false,
		VerifyOnStart:    true,
		SeedRatioLimit:   0,
		SeedTimeLimit:    0,
	}
}

// TrackerEntry holds tracker state.
type TrackerEntry struct {
	URL        string
	Enabled    bool
	Tier       int
	LastStatus string
	LastError  string
	Seeders    int
	Leechers   int
	PeersFound int
	LastUpdate time.Time
	NextUpdate time.Time
}

// Client manages a single torrent download.
type Client struct {
	config   Config
	metainfo *metainfo.MetaInfo
	peerID   [20]byte

	pieceManager *piece.Manager
	bitfield     bitfield.Bitfield
	blocklist    *blocklist.Blocklist

	peers     map[string]*peer.Conn
	peerAddrs []tracker.Peer
	peersLock sync.RWMutex

	// Tracker management
	trackers     []*TrackerEntry
	trackersLock sync.RWMutex
	dhtNodes     atomic.Int32

	state      State
	stateLock  sync.RWMutex
	lastError  error

	downloaded atomic.Int64
	uploaded   atomic.Int64
	lastStats  Stats
	statsTime  time.Time

	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup

	// Callbacks
	OnStateChange func(State)
	OnProgress    func(Stats)
	OnComplete    func()
	OnError       func(error)
	Logger        *log.Logger
}

// New creates a new BitTorrent client for the given torrent.
func New(mi *metainfo.MetaInfo, cfg Config) *Client {
	ctx, cancel := context.WithCancel(context.Background())

	c := &Client{
		config:    cfg,
		metainfo:  mi,
		peerID:    metainfo.GeneratePeerID(),
		peers:     make(map[string]*peer.Conn),
		trackers:  make([]*TrackerEntry, 0),
		blocklist: blocklist.New(),
		ctx:       ctx,
		cancel:    cancel,
		Logger:    log.New(io.Discard, "", 0), // Silent by default
	}

	// Initialize piece manager
	c.pieceManager = piece.NewManager(
		mi.Info.PieceLength,
		mi.Info.TotalLength(),
		hashesToArray(mi.Info.Pieces),
	)

	// Initialize bitfield
	c.bitfield = bitfield.New(c.pieceManager.NumPieces())

	// Initialize trackers from metainfo
	c.initTrackers()

	// Load blocklist if configured
	if cfg.BlocklistPath != "" {
		if err := c.blocklist.LoadFromFile(cfg.BlocklistPath); err != nil {
			c.log("Failed to load blocklist from file: %v", err)
		} else {
			c.log("Loaded blocklist with %d ranges", c.blocklist.Count())
		}
	} else if cfg.BlocklistURL != "" {
		if err := c.blocklist.LoadFromURL(cfg.BlocklistURL); err != nil {
			c.log("Failed to load blocklist from URL: %v", err)
		} else {
			c.log("Loaded blocklist with %d ranges", c.blocklist.Count())
		}
	}

	return c
}

func (c *Client) initTrackers() {
	c.trackersLock.Lock()
	defer c.trackersLock.Unlock()

	seen := make(map[string]bool)

	// Add main announce URL
	if c.metainfo.Announce != "" && !seen[c.metainfo.Announce] {
		c.trackers = append(c.trackers, &TrackerEntry{
			URL:        c.metainfo.Announce,
			Enabled:    true,
			Tier:       0,
			LastStatus: "Not contacted",
		})
		seen[c.metainfo.Announce] = true
	}

	// Add announce-list trackers
	for tier, urls := range c.metainfo.AnnounceList {
		for _, url := range urls {
			if !seen[url] {
				c.trackers = append(c.trackers, &TrackerEntry{
					URL:        url,
					Enabled:    true,
					Tier:       tier + 1,
					LastStatus: "Not contacted",
				})
				seen[url] = true
			}
		}
	}
}

// Blocklist returns the client's blocklist for external management.
func (c *Client) Blocklist() *blocklist.Blocklist {
	return c.blocklist
}

// Config returns the current client configuration.
func (c *Client) Config() Config {
	return c.config
}

// Trackers returns the list of trackers.
func (c *Client) Trackers() []*TrackerEntry {
	c.trackersLock.RLock()
	defer c.trackersLock.RUnlock()

	result := make([]*TrackerEntry, len(c.trackers))
	copy(result, c.trackers)
	return result
}

// AddTracker adds a new tracker URL.
func (c *Client) AddTracker(url string) {
	c.trackersLock.Lock()
	defer c.trackersLock.Unlock()

	// Check if already exists
	for _, t := range c.trackers {
		if t.URL == url {
			return
		}
	}

	c.trackers = append(c.trackers, &TrackerEntry{
		URL:        url,
		Enabled:    true,
		Tier:       len(c.metainfo.AnnounceList) + 1,
		LastStatus: "Not contacted",
	})
}

// RemoveTracker removes a tracker by URL.
func (c *Client) RemoveTracker(url string) {
	c.trackersLock.Lock()
	defer c.trackersLock.Unlock()

	for i, t := range c.trackers {
		if t.URL == url {
			c.trackers = append(c.trackers[:i], c.trackers[i+1:]...)
			return
		}
	}
}

// SetTrackerEnabled enables or disables a tracker.
func (c *Client) SetTrackerEnabled(url string, enabled bool) {
	c.trackersLock.Lock()
	defer c.trackersLock.Unlock()

	for _, t := range c.trackers {
		if t.URL == url {
			t.Enabled = enabled
			return
		}
	}
}

// DHTNodes returns the number of DHT nodes.
func (c *Client) DHTNodes() int {
	return int(c.dhtNodes.Load())
}

// SaveResumeData saves the bitfield to disk for resuming later.
func (c *Client) SaveResumeData() error {
	if c.config.ResumeDataPath == "" {
		return nil // No path configured
	}

	// Create directory if needed
	dir := filepath.Dir(c.config.ResumeDataPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	// Write bitfield to file
	return os.WriteFile(c.config.ResumeDataPath, c.bitfield.Bytes(), 0644)
}

// LoadResumeData loads the bitfield from disk and restores piece state.
func (c *Client) LoadResumeData() error {
	if c.config.ResumeDataPath == "" {
		return nil // No path configured
	}

	data, err := os.ReadFile(c.config.ResumeDataPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // No resume data yet
		}
		return err
	}

	// Verify the bitfield size matches
	expectedSize := (c.pieceManager.NumPieces() + 7) / 8
	if len(data) != expectedSize {
		c.log("Resume data size mismatch, ignoring")
		return nil
	}

	// Restore bitfield
	c.bitfield = bitfield.Bitfield(data)

	// Mark pieces as complete in the piece manager
	for i := 0; i < c.pieceManager.NumPieces(); i++ {
		if c.bitfield.Has(i) {
			c.pieceManager.MarkComplete(i)
		}
	}

	c.log("Loaded resume data: %d/%d pieces complete", c.pieceManager.CompletedCount(), c.pieceManager.NumPieces())
	return nil
}

// SetResumeDataPath sets the path for resume data storage.
func (c *Client) SetResumeDataPath(path string) {
	c.config.ResumeDataPath = path
}

func hashesToArray(hashes []metainfo.Hash) [][20]byte {
	result := make([][20]byte, len(hashes))
	for i, h := range hashes {
		result[i] = h
	}
	return result
}

// Start begins the download process.
func (c *Client) Start() error {
	c.setState(StateStarting)
	c.log("Starting download of %s", c.metainfo.Info.Name)

	// Verify download directory
	if err := os.MkdirAll(c.config.DownloadDir, 0755); err != nil {
		c.handleError(fmt.Errorf("failed to create download dir: %w", err))
		return err
	}

	// Check for existing data
	c.checkExistingData()

	// Start peer discovery
	c.wg.Add(1)
	go c.peerDiscoveryLoop()

	// Start download workers
	c.wg.Add(1)
	go c.downloadLoop()

	c.setState(StateDownloading)
	return nil
}

// Stop halts the download process.
func (c *Client) Stop() {
	c.log("Stopping client")
	c.cancel()

	// Close all peer connections
	c.peersLock.Lock()
	for addr, conn := range c.peers {
		conn.Close()
		delete(c.peers, addr)
	}
	c.peersLock.Unlock()

	c.wg.Wait()
	c.setState(StateStopped)
}

// Wait blocks until the download is complete or stopped.
func (c *Client) Wait() error {
	c.wg.Wait()
	return c.lastError
}

// State returns the current state.
func (c *Client) State() State {
	c.stateLock.RLock()
	defer c.stateLock.RUnlock()
	return c.state
}

// Stats returns current statistics.
func (c *Client) Stats() Stats {
	c.peersLock.RLock()
	peersConnected := len(c.peers)
	peersTotal := len(c.peerAddrs)
	c.peersLock.RUnlock()

	now := time.Now()
	elapsed := now.Sub(c.statsTime).Seconds()

	downloaded := c.downloaded.Load()
	uploaded := c.uploaded.Load()

	var downloadSpeed, uploadSpeed float64
	if elapsed > 0 {
		downloadSpeed = float64(downloaded-c.lastStats.Downloaded) / elapsed
		uploadSpeed = float64(uploaded-c.lastStats.Uploaded) / elapsed
	}

	// Build tracker stats
	c.trackersLock.RLock()
	trackerStats := make([]TrackerStats, len(c.trackers))
	for i, t := range c.trackers {
		nextUpdate := 0
		if !t.NextUpdate.IsZero() && t.NextUpdate.After(now) {
			nextUpdate = int(t.NextUpdate.Sub(now).Seconds())
		}
		status := t.LastStatus
		if !t.Enabled {
			status = "Disabled"
		}
		trackerStats[i] = TrackerStats{
			URL:        t.URL,
			Status:     status,
			Seeders:    t.Seeders,
			Leechers:   t.Leechers,
			Peers:      t.PeersFound,
			LastError:  t.LastError,
			NextUpdate: nextUpdate,
		}
	}
	c.trackersLock.RUnlock()

	stats := Stats{
		Downloaded:     downloaded,
		Uploaded:       uploaded,
		DownloadSpeed:  downloadSpeed,
		UploadSpeed:    uploadSpeed,
		PeersConnected: peersConnected,
		PeersTotal:     peersTotal,
		PiecesComplete: c.pieceManager.CompletedCount(),
		PiecesTotal:    c.pieceManager.NumPieces(),
		Progress:       c.pieceManager.Progress(),
		DHTNodes:       int(c.dhtNodes.Load()),
		TrackerStatus:  trackerStats,
	}

	c.lastStats = stats
	c.statsTime = now

	return stats
}

// InfoHash returns the torrent's info hash.
func (c *Client) InfoHash() [20]byte {
	return c.metainfo.InfoHash
}

// Name returns the torrent name.
func (c *Client) Name() string {
	return c.metainfo.Info.Name
}

// TotalSize returns the total torrent size.
func (c *Client) TotalSize() int64 {
	return c.metainfo.Info.TotalLength()
}

func (c *Client) setState(s State) {
	c.stateLock.Lock()
	c.state = s
	c.stateLock.Unlock()

	if c.OnStateChange != nil {
		c.OnStateChange(s)
	}
}

func (c *Client) handleError(err error) {
	c.lastError = err
	c.setState(StateError)
	if c.OnError != nil {
		c.OnError(err)
	}
}

func (c *Client) log(format string, args ...interface{}) {
	if c.Logger != nil {
		c.Logger.Printf(format, args...)
	}
}

func (c *Client) checkExistingData() {
	// For single file torrents
	if !c.metainfo.Info.IsMultiFile() {
		path := filepath.Join(c.config.DownloadDir, c.metainfo.Info.Name)
		c.verifyFile(path)
		return
	}

	// For multi-file torrents
	for _, file := range c.metainfo.Info.Files {
		path := filepath.Join(c.config.DownloadDir, c.metainfo.Info.Name, file.FullPath())
		c.verifyFile(path)
	}
}

func (c *Client) verifyFile(path string) {
	// TODO: Implement proper piece verification from existing files
	// For now, we just check if the file exists
	if _, err := os.Stat(path); err == nil {
		c.log("Found existing file: %s", path)
	}
}

func (c *Client) peerDiscoveryLoop() {
	defer c.wg.Done()

	// Try each tracker
	c.trackersLock.RLock()
	trackersCopy := make([]*TrackerEntry, len(c.trackers))
	copy(trackersCopy, c.trackers)
	c.trackersLock.RUnlock()

	for _, te := range trackersCopy {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		if !te.Enabled {
			continue
		}

		c.announceToTrackerEntry(te)
	}

	// Periodic re-announce
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			c.trackersLock.RLock()
			trackersCopy := make([]*TrackerEntry, len(c.trackers))
			copy(trackersCopy, c.trackers)
			c.trackersLock.RUnlock()

			now := time.Now()
			for _, te := range trackersCopy {
				if !te.Enabled {
					continue
				}
				// Only re-announce if it's time
				if te.NextUpdate.IsZero() || now.After(te.NextUpdate) {
					c.announceToTrackerEntry(te)
				}
			}
		}
	}
}

func (c *Client) announceToTrackerEntry(te *TrackerEntry) {
	c.log("Contacting tracker: %s", te.URL)

	c.trackersLock.Lock()
	te.LastStatus = "Updating"
	te.LastUpdate = time.Now()
	c.trackersLock.Unlock()

	t, err := tracker.New(te.URL, tracker.DefaultConfig())
	if err != nil {
		c.trackersLock.Lock()
		te.LastStatus = "Error"
		te.LastError = err.Error()
		te.NextUpdate = time.Now().Add(5 * time.Minute)
		c.trackersLock.Unlock()
		c.log("Tracker error: %v", err)
		return
	}
	defer t.Close()

	req := tracker.AnnounceRequest{
		InfoHash:   c.metainfo.InfoHash,
		PeerID:     c.peerID,
		Port:       c.config.Port,
		Uploaded:   c.uploaded.Load(),
		Downloaded: c.downloaded.Load(),
		Left:       c.pieceManager.BytesRemaining(),
		Event:      tracker.EventStarted,
		Compact:    true,
		NumWant:    50,
	}

	resp, err := t.Announce(req)
	if err != nil {
		c.trackersLock.Lock()
		te.LastStatus = "Error"
		te.LastError = err.Error()
		te.NextUpdate = time.Now().Add(5 * time.Minute)
		c.trackersLock.Unlock()
		c.log("Tracker error: %v", err)
		return
	}

	c.trackersLock.Lock()
	te.LastStatus = "Working"
	te.LastError = ""
	te.Seeders = resp.Seeders
	te.Leechers = resp.Leechers
	te.PeersFound = len(resp.Peers)
	if resp.Interval > 0 {
		te.NextUpdate = time.Now().Add(time.Duration(resp.Interval) * time.Second)
	} else {
		te.NextUpdate = time.Now().Add(30 * time.Minute)
	}
	c.trackersLock.Unlock()

	c.log("Got %d peers from tracker", len(resp.Peers))
	c.addPeers(resp.Peers)
}

func (c *Client) announceToTracker(trackerURL string) ([]tracker.Peer, error) {
	t, err := tracker.New(trackerURL, tracker.DefaultConfig())
	if err != nil {
		return nil, err
	}
	defer t.Close()

	req := tracker.AnnounceRequest{
		InfoHash:   c.metainfo.InfoHash,
		PeerID:     c.peerID,
		Port:       c.config.Port,
		Uploaded:   c.uploaded.Load(),
		Downloaded: c.downloaded.Load(),
		Left:       c.pieceManager.BytesRemaining(),
		Event:      tracker.EventStarted,
		Compact:    true,
		NumWant:    50,
	}

	resp, err := t.Announce(req)
	if err != nil {
		return nil, err
	}

	return resp.Peers, nil
}

func (c *Client) addPeers(peers []tracker.Peer) {
	c.peersLock.Lock()
	defer c.peersLock.Unlock()

	for _, p := range peers {
		addr := p.Addr()
		// Check if we already have this peer
		found := false
		for _, existing := range c.peerAddrs {
			if existing.Addr() == addr {
				found = true
				break
			}
		}
		if !found {
			c.peerAddrs = append(c.peerAddrs, p)
		}
	}
}

func (c *Client) downloadLoop() {
	defer c.wg.Done()

	// Connection limiter
	connSem := make(chan struct{}, c.config.MaxConnections)

	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		// Check if complete
		if c.pieceManager.IsComplete() {
			c.log("Download complete!")
			c.setState(StateSeeding)
			if c.OnComplete != nil {
				c.OnComplete()
			}
			return
		}

		// Get next peer to connect to
		peerAddr := c.getNextPeer()
		if peerAddr == "" {
			time.Sleep(time.Second)
			continue
		}

		// Rate limit connections
		select {
		case connSem <- struct{}{}:
		case <-c.ctx.Done():
			return
		}

		c.wg.Add(1)
		go func(addr string) {
			defer c.wg.Done()
			defer func() { <-connSem }()

			c.handlePeer(addr)
		}(peerAddr)
	}
}

func (c *Client) getNextPeer() string {
	c.peersLock.Lock()
	defer c.peersLock.Unlock()

	for _, p := range c.peerAddrs {
		addr := p.Addr()
		if _, connected := c.peers[addr]; !connected {
			// Check blocklist
			if c.blocklist.IsBlockedAddr(addr) {
				c.log("Peer %s is blocked", addr)
				continue
			}
			return addr
		}
	}
	return ""
}

func (c *Client) handlePeer(addr string) {
	c.log("Connecting to peer: %s", addr)

	conn, err := peer.Dial(addr, c.metainfo.InfoHash, c.peerID, 10*time.Second)
	if err != nil {
		c.log("Failed to connect to %s: %v", addr, err)
		return
	}
	defer conn.Close()

	c.peersLock.Lock()
	c.peers[addr] = conn
	c.peersLock.Unlock()

	defer func() {
		c.peersLock.Lock()
		delete(c.peers, addr)
		c.peersLock.Unlock()
	}()

	c.log("Connected to peer: %s", addr)

	// Send our bitfield
	if err := conn.SendBitfield(c.bitfield); err != nil {
		c.log("Failed to send bitfield: %v", err)
		return
	}

	// Send interested
	if err := conn.SendInterested(); err != nil {
		c.log("Failed to send interested: %v", err)
		return
	}

	// Message loop
	for {
		select {
		case <-c.ctx.Done():
			return
		default:
		}

		msg, err := conn.Read()
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			c.log("Read error from %s: %v", addr, err)
			return
		}

		if err := conn.HandleMessage(msg); err != nil {
			c.log("Handle error: %v", err)
			continue
		}

		// If unchoked, request pieces
		if !conn.IsChoked() {
			c.requestPieces(conn)
		}

		// Handle piece data
		if msg != nil && msg.ID == peer.MsgPiece {
			c.handlePieceMessage(msg)
		}
	}
}

func (c *Client) requestPieces(conn *peer.Conn) {
	// Find a piece to download
	pieceIndex := c.pieceManager.NextPiece(func(i int) bool {
		return conn.HasPiece(i)
	})

	if pieceIndex < 0 {
		return
	}

	p := c.pieceManager.GetPiece(pieceIndex)
	if p == nil {
		return
	}

	// Request all blocks for this piece
	for _, block := range p.PendingBlocks() {
		if err := conn.SendRequest(pieceIndex, block.Begin, block.Length); err != nil {
			c.log("Failed to send request: %v", err)
			c.pieceManager.MarkAvailable(pieceIndex)
			return
		}
	}
}

func (c *Client) handlePieceMessage(msg *peer.Message) {
	index, begin, data, err := peer.ParsePiece(msg)
	if err != nil {
		c.log("Invalid piece message: %v", err)
		return
	}

	p := c.pieceManager.GetPiece(index)
	if p == nil {
		return
	}

	if err := p.AddBlock(begin, data); err != nil {
		c.log("Failed to add block: %v", err)
		return
	}

	c.downloaded.Add(int64(len(data)))

	// Check if piece is complete
	if p.IsComplete() {
		if p.Verify() {
			c.log("Piece %d verified", index)
			c.pieceManager.MarkComplete(index)
			c.bitfield.Set(index)

			// Write piece to disk
			if err := c.writePiece(index, p.Data); err != nil {
				c.log("Failed to write piece %d: %v", index, err)
			}

			// Save resume data (non-blocking)
			go c.SaveResumeData()

			// Notify progress
			if c.OnProgress != nil {
				c.OnProgress(c.Stats())
			}
		} else {
			c.log("Piece %d verification failed, resetting", index)
			p.Reset()
			c.pieceManager.MarkAvailable(index)
		}
	}
}

func (c *Client) writePiece(index int, data []byte) error {
	// Calculate file offset and write data
	offset := int64(index) * c.metainfo.Info.PieceLength

	if !c.metainfo.Info.IsMultiFile() {
		// Single file mode
		path := filepath.Join(c.config.DownloadDir, c.metainfo.Info.Name)
		return c.writePieceToFile(path, offset, data)
	}

	// Multi-file mode
	// TODO: Handle pieces spanning multiple files
	// For now, simplified single-file handling
	return c.writePieceMultiFile(offset, data)
}

func (c *Client) writePieceToFile(path string, offset int64, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	if _, err := f.Seek(offset, 0); err != nil {
		return err
	}

	_, err = f.Write(data)
	return err
}

func (c *Client) writePieceMultiFile(offset int64, data []byte) error {
	// Track position within data
	dataOffset := 0
	fileOffset := int64(0)

	for _, file := range c.metainfo.Info.Files {
		fileEnd := fileOffset + file.Length

		// Check if this piece overlaps with this file
		if offset < fileEnd && int64(dataOffset) < int64(len(data)) {
			// Calculate where in the file to write
			writeOffset := int64(0)
			if offset > fileOffset {
				writeOffset = offset - fileOffset
			}

			// Calculate how much to write
			remainingInFile := file.Length - writeOffset
			remainingData := int64(len(data) - dataOffset)
			toWrite := remainingInFile
			if remainingData < toWrite {
				toWrite = remainingData
			}

			path := filepath.Join(c.config.DownloadDir, c.metainfo.Info.Name, file.FullPath())
			err := c.writePieceToFile(path, writeOffset, data[dataOffset:dataOffset+int(toWrite)])
			if err != nil {
				return err
			}

			dataOffset += int(toWrite)
			offset += toWrite
		}

		fileOffset = fileEnd
	}

	return nil
}
