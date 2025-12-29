// Package piece manages piece and block operations for BitTorrent downloads.
package piece

import (
	"crypto/sha1"
	"errors"
	"sync"
)

const (
	// BlockSize is the standard block size (16 KB).
	BlockSize = 16384
)

var (
	ErrHashMismatch  = errors.New("piece: hash verification failed")
	ErrInvalidIndex  = errors.New("piece: invalid index")
	ErrInvalidOffset = errors.New("piece: invalid offset")
	ErrAlreadyHave   = errors.New("piece: already have this piece")
)

// Block represents a single block within a piece.
type Block struct {
	Index  int  // Block index within the piece
	Begin  int  // Byte offset within the piece
	Length int  // Block size in bytes
	Data   []byte
	Done   bool
}

// Piece represents a single piece of the torrent.
type Piece struct {
	Index       int
	Hash        [20]byte
	Length      int64
	Blocks      []*Block
	Data        []byte
	NumBlocks   int
	BlocksDone  int
	mu          sync.Mutex
}

// NewPiece creates a new piece with the given parameters.
func NewPiece(index int, length int64, hash [20]byte) *Piece {
	numBlocks := int((length + BlockSize - 1) / BlockSize)
	blocks := make([]*Block, numBlocks)

	for i := 0; i < numBlocks; i++ {
		blockLength := BlockSize
		begin := i * BlockSize

		// Last block may be smaller
		if int64(begin+blockLength) > length {
			blockLength = int(length) - begin
		}

		blocks[i] = &Block{
			Index:  i,
			Begin:  begin,
			Length: blockLength,
		}
	}

	return &Piece{
		Index:     index,
		Hash:      hash,
		Length:    length,
		Blocks:    blocks,
		Data:      make([]byte, length),
		NumBlocks: numBlocks,
	}
}

// AddBlock adds a block's data to the piece.
func (p *Piece) AddBlock(begin int, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Find the block
	blockIndex := begin / BlockSize
	if blockIndex < 0 || blockIndex >= len(p.Blocks) {
		return ErrInvalidOffset
	}

	block := p.Blocks[blockIndex]
	if block.Begin != begin {
		return ErrInvalidOffset
	}

	if block.Done {
		return nil // Already have this block
	}

	// Copy data
	copy(p.Data[begin:begin+len(data)], data)
	block.Data = data
	block.Done = true
	p.BlocksDone++

	return nil
}

// IsComplete returns true if all blocks have been received.
func (p *Piece) IsComplete() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.BlocksDone == p.NumBlocks
}

// Verify checks if the piece data matches its expected hash.
func (p *Piece) Verify() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	hash := sha1.Sum(p.Data)
	return hash == p.Hash
}

// Reset clears all block data (e.g., after verification failure).
func (p *Piece) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, block := range p.Blocks {
		block.Done = false
		block.Data = nil
	}
	p.BlocksDone = 0
	p.Data = make([]byte, p.Length)
}

// NextBlock returns the next incomplete block, or nil if all blocks are done.
func (p *Piece) NextBlock() *Block {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, block := range p.Blocks {
		if !block.Done {
			return block
		}
	}
	return nil
}

// PendingBlocks returns all incomplete blocks.
func (p *Piece) PendingBlocks() []*Block {
	p.mu.Lock()
	defer p.mu.Unlock()

	var pending []*Block
	for _, block := range p.Blocks {
		if !block.Done {
			pending = append(pending, block)
		}
	}
	return pending
}

// Progress returns the completion percentage (0-100).
func (p *Piece) Progress() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.NumBlocks == 0 {
		return 100.0
	}
	return float64(p.BlocksDone) / float64(p.NumBlocks) * 100.0
}

// Manager manages all pieces for a torrent.
type Manager struct {
	pieces     []*Piece
	numPieces  int
	pieceSize  int64
	totalSize  int64
	hashes     [][20]byte
	completed  map[int]bool
	inProgress map[int]bool
	mu         sync.RWMutex
}

// NewManager creates a new piece manager.
func NewManager(pieceSize int64, totalSize int64, hashes [][20]byte) *Manager {
	numPieces := len(hashes)
	pieces := make([]*Piece, numPieces)

	for i := 0; i < numPieces; i++ {
		length := pieceSize
		// Last piece may be smaller
		if i == numPieces-1 {
			remaining := totalSize % pieceSize
			if remaining > 0 {
				length = remaining
			}
		}
		pieces[i] = NewPiece(i, length, hashes[i])
	}

	return &Manager{
		pieces:     pieces,
		numPieces:  numPieces,
		pieceSize:  pieceSize,
		totalSize:  totalSize,
		hashes:     hashes,
		completed:  make(map[int]bool),
		inProgress: make(map[int]bool),
	}
}

// GetPiece returns the piece at the given index.
func (m *Manager) GetPiece(index int) *Piece {
	if index < 0 || index >= len(m.pieces) {
		return nil
	}
	return m.pieces[index]
}

// NumPieces returns the total number of pieces.
func (m *Manager) NumPieces() int {
	return m.numPieces
}

// PieceSize returns the standard piece size.
func (m *Manager) PieceSize() int64 {
	return m.pieceSize
}

// TotalSize returns the total torrent size.
func (m *Manager) TotalSize() int64 {
	return m.totalSize
}

// IsComplete returns true if all pieces are complete.
func (m *Manager) IsComplete() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.completed) == m.numPieces
}

// CompletedCount returns the number of completed pieces.
func (m *Manager) CompletedCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.completed)
}

// Progress returns the overall completion percentage.
func (m *Manager) Progress() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.numPieces == 0 {
		return 100.0
	}
	return float64(len(m.completed)) / float64(m.numPieces) * 100.0
}

// BytesCompleted returns the number of bytes downloaded.
func (m *Manager) BytesCompleted() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var total int64
	for index := range m.completed {
		total += m.pieces[index].Length
	}
	return total
}

// BytesRemaining returns the number of bytes left to download.
func (m *Manager) BytesRemaining() int64 {
	return m.totalSize - m.BytesCompleted()
}

// MarkComplete marks a piece as complete.
func (m *Manager) MarkComplete(index int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.completed[index] = true
	delete(m.inProgress, index)
}

// MarkInProgress marks a piece as being downloaded.
func (m *Manager) MarkInProgress(index int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.completed[index] || m.inProgress[index] {
		return false
	}
	m.inProgress[index] = true
	return true
}

// MarkAvailable marks a piece as available for download again.
func (m *Manager) MarkAvailable(index int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.inProgress, index)
}

// IsCompleted returns true if the piece is complete.
func (m *Manager) IsCompleted(index int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.completed[index]
}

// IsInProgress returns true if the piece is being downloaded.
func (m *Manager) IsInProgress(index int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.inProgress[index]
}

// NextPiece returns the index of the next piece to download from the available set.
// Returns -1 if no pieces are available.
func (m *Manager) NextPiece(available func(int) bool) int {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i := 0; i < m.numPieces; i++ {
		if !m.completed[i] && !m.inProgress[i] && available(i) {
			m.inProgress[i] = true
			return i
		}
	}
	return -1
}

// RarestFirst returns pieces sorted by rarity (how many peers have them).
func (m *Manager) RarestFirst(peerHas func(pieceIndex int) int) []int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	type pieceRarity struct {
		index  int
		rarity int
	}

	var available []pieceRarity
	for i := 0; i < m.numPieces; i++ {
		if !m.completed[i] && !m.inProgress[i] {
			available = append(available, pieceRarity{
				index:  i,
				rarity: peerHas(i),
			})
		}
	}

	// Sort by rarity (ascending - rarest first)
	for i := 0; i < len(available)-1; i++ {
		for j := i + 1; j < len(available); j++ {
			if available[j].rarity < available[i].rarity {
				available[i], available[j] = available[j], available[i]
			}
		}
	}

	result := make([]int, len(available))
	for i, p := range available {
		result[i] = p.index
	}
	return result
}

// GetCompletedPieces returns a list of completed piece indices.
func (m *Manager) GetCompletedPieces() []int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	pieces := make([]int, 0, len(m.completed))
	for i := range m.completed {
		pieces = append(pieces, i)
	}
	return pieces
}

// SetCompleted marks multiple pieces as complete (for resuming).
func (m *Manager) SetCompleted(indices []int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, i := range indices {
		if i >= 0 && i < m.numPieces {
			m.completed[i] = true
		}
	}
}
