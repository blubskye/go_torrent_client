// Package bitfield implements a bit array for tracking piece availability.
package bitfield

import "fmt"

// Bitfield represents a compact bit array.
type Bitfield []byte

// New creates a new bitfield with the given number of bits.
func New(numBits int) Bitfield {
	numBytes := (numBits + 7) / 8
	return make(Bitfield, numBytes)
}

// Has returns true if the bit at index is set.
func (bf Bitfield) Has(index int) bool {
	if index < 0 || index >= len(bf)*8 {
		return false
	}
	byteIndex := index / 8
	bitIndex := 7 - (index % 8) // MSB first
	return bf[byteIndex]&(1<<bitIndex) != 0
}

// Set sets the bit at index.
func (bf Bitfield) Set(index int) {
	if index < 0 || index >= len(bf)*8 {
		return
	}
	byteIndex := index / 8
	bitIndex := 7 - (index % 8)
	bf[byteIndex] |= 1 << bitIndex
}

// Clear clears the bit at index.
func (bf Bitfield) Clear(index int) {
	if index < 0 || index >= len(bf)*8 {
		return
	}
	byteIndex := index / 8
	bitIndex := 7 - (index % 8)
	bf[byteIndex] &^= 1 << bitIndex
}

// Count returns the number of set bits.
func (bf Bitfield) Count() int {
	count := 0
	for _, b := range bf {
		count += popCount(b)
	}
	return count
}

// NumBits returns the total number of bits (including padding).
func (bf Bitfield) NumBits() int {
	return len(bf) * 8
}

// IsComplete returns true if all bits up to numPieces are set.
func (bf Bitfield) IsComplete(numPieces int) bool {
	for i := 0; i < numPieces; i++ {
		if !bf.Has(i) {
			return false
		}
	}
	return true
}

// Copy returns a copy of the bitfield.
func (bf Bitfield) Copy() Bitfield {
	cp := make(Bitfield, len(bf))
	copy(cp, bf)
	return cp
}

// Bytes returns the underlying byte slice.
func (bf Bitfield) Bytes() []byte {
	return []byte(bf)
}

// String returns a string representation for debugging.
func (bf Bitfield) String() string {
	return fmt.Sprintf("Bitfield{len=%d, count=%d}", len(bf)*8, bf.Count())
}

// MissingPieces returns indices of pieces we don't have that the peer has.
func (bf Bitfield) MissingPieces(peer Bitfield, numPieces int) []int {
	var missing []int
	for i := 0; i < numPieces; i++ {
		if !bf.Has(i) && peer.Has(i) {
			missing = append(missing, i)
		}
	}
	return missing
}

// popCount returns the number of set bits in a byte.
func popCount(b byte) int {
	count := 0
	for b != 0 {
		count += int(b & 1)
		b >>= 1
	}
	return count
}
