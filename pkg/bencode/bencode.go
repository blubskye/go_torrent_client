// Package bencode implements encoding and decoding of bencoded data.
// Bencoding is used in .torrent files and tracker communication.
//
// Format:
//   - Integers: i<number>e (e.g., i42e)
//   - Strings: <length>:<data> (e.g., 4:spam)
//   - Lists: l<items>e (e.g., l4:spami42ee)
//   - Dicts: d<key><value>...e (keys must be strings, sorted)
package bencode

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
)

var (
	ErrInvalidFormat  = errors.New("bencode: invalid format")
	ErrUnexpectedEOF  = errors.New("bencode: unexpected end of data")
	ErrInvalidInteger = errors.New("bencode: invalid integer")
	ErrInvalidString  = errors.New("bencode: invalid string length")
	ErrInvalidDict    = errors.New("bencode: dictionary keys must be strings")
	ErrUnsupportedType = errors.New("bencode: unsupported type for encoding")
)

// Decoder reads and decodes bencoded data from an input stream.
type Decoder struct {
	r *bufio.Reader
}

// NewDecoder returns a new decoder that reads from r.
func NewDecoder(r io.Reader) *Decoder {
	return &Decoder{r: bufio.NewReader(r)}
}

// Decode reads the next bencoded value and returns it.
// Returns one of: int64, string, []byte, []interface{}, or map[string]interface{}
func (d *Decoder) Decode() (interface{}, error) {
	return d.decodeValue()
}

func (d *Decoder) decodeValue() (interface{}, error) {
	b, err := d.r.ReadByte()
	if err != nil {
		if err == io.EOF {
			return nil, ErrUnexpectedEOF
		}
		return nil, err
	}

	switch {
	case b == 'i':
		return d.decodeInteger()
	case b == 'l':
		return d.decodeList()
	case b == 'd':
		return d.decodeDict()
	case b >= '0' && b <= '9':
		d.r.UnreadByte()
		return d.decodeString()
	default:
		return nil, fmt.Errorf("%w: unexpected character '%c'", ErrInvalidFormat, b)
	}
}

func (d *Decoder) decodeInteger() (int64, error) {
	// Read until 'e'
	numStr, err := d.r.ReadString('e')
	if err != nil {
		return 0, ErrUnexpectedEOF
	}
	// Remove trailing 'e'
	numStr = numStr[:len(numStr)-1]

	// Validate: no leading zeros (except for 0 itself), no negative zero
	if len(numStr) > 1 && numStr[0] == '0' {
		return 0, ErrInvalidInteger
	}
	if numStr == "-0" {
		return 0, ErrInvalidInteger
	}
	if len(numStr) > 1 && numStr[0] == '-' && numStr[1] == '0' {
		return 0, ErrInvalidInteger
	}

	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil {
		return 0, ErrInvalidInteger
	}
	return n, nil
}

func (d *Decoder) decodeString() ([]byte, error) {
	// Read length
	lenStr, err := d.r.ReadString(':')
	if err != nil {
		return nil, ErrUnexpectedEOF
	}
	lenStr = lenStr[:len(lenStr)-1]

	length, err := strconv.ParseInt(lenStr, 10, 64)
	if err != nil || length < 0 {
		return nil, ErrInvalidString
	}

	// Read exactly 'length' bytes
	data := make([]byte, length)
	_, err = io.ReadFull(d.r, data)
	if err != nil {
		return nil, ErrUnexpectedEOF
	}

	return data, nil
}

func (d *Decoder) decodeList() ([]interface{}, error) {
	var list []interface{}

	for {
		b, err := d.r.ReadByte()
		if err != nil {
			return nil, ErrUnexpectedEOF
		}
		if b == 'e' {
			return list, nil
		}
		d.r.UnreadByte()

		val, err := d.decodeValue()
		if err != nil {
			return nil, err
		}
		list = append(list, val)
	}
}

func (d *Decoder) decodeDict() (map[string]interface{}, error) {
	dict := make(map[string]interface{})

	for {
		b, err := d.r.ReadByte()
		if err != nil {
			return nil, ErrUnexpectedEOF
		}
		if b == 'e' {
			return dict, nil
		}
		d.r.UnreadByte()

		// Key must be a string
		keyBytes, err := d.decodeString()
		if err != nil {
			return nil, err
		}
		key := string(keyBytes)

		// Value can be anything
		val, err := d.decodeValue()
		if err != nil {
			return nil, err
		}
		dict[key] = val
	}
}

// Unmarshal decodes bencoded data from a byte slice.
func Unmarshal(data []byte) (interface{}, error) {
	decoder := NewDecoder(bytes.NewReader(data))
	return decoder.Decode()
}

// Encoder writes bencoded data to an output stream.
type Encoder struct {
	w io.Writer
}

// NewEncoder returns a new encoder that writes to w.
func NewEncoder(w io.Writer) *Encoder {
	return &Encoder{w: w}
}

// Encode writes the bencoded form of v to the stream.
func (e *Encoder) Encode(v interface{}) error {
	data, err := Marshal(v)
	if err != nil {
		return err
	}
	_, err = e.w.Write(data)
	return err
}

// Marshal returns the bencoded form of v.
func Marshal(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	if err := marshal(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshal(buf *bytes.Buffer, v interface{}) error {
	switch val := v.(type) {
	case int:
		return marshalInt(buf, int64(val))
	case int64:
		return marshalInt(buf, val)
	case uint:
		return marshalInt(buf, int64(val))
	case uint64:
		return marshalInt(buf, int64(val))
	case string:
		return marshalString(buf, []byte(val))
	case []byte:
		return marshalString(buf, val)
	case []interface{}:
		return marshalList(buf, val)
	case map[string]interface{}:
		return marshalDict(buf, val)
	default:
		return fmt.Errorf("%w: %T", ErrUnsupportedType, v)
	}
}

func marshalInt(buf *bytes.Buffer, n int64) error {
	buf.WriteByte('i')
	buf.WriteString(strconv.FormatInt(n, 10))
	buf.WriteByte('e')
	return nil
}

func marshalString(buf *bytes.Buffer, s []byte) error {
	buf.WriteString(strconv.Itoa(len(s)))
	buf.WriteByte(':')
	buf.Write(s)
	return nil
}

func marshalList(buf *bytes.Buffer, list []interface{}) error {
	buf.WriteByte('l')
	for _, item := range list {
		if err := marshal(buf, item); err != nil {
			return err
		}
	}
	buf.WriteByte('e')
	return nil
}

func marshalDict(buf *bytes.Buffer, dict map[string]interface{}) error {
	// Keys must be sorted
	keys := make([]string, 0, len(dict))
	for k := range dict {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	buf.WriteByte('d')
	for _, k := range keys {
		if err := marshalString(buf, []byte(k)); err != nil {
			return err
		}
		if err := marshal(buf, dict[k]); err != nil {
			return err
		}
	}
	buf.WriteByte('e')
	return nil
}

// Dict is a helper type for building dictionaries for encoding.
type Dict map[string]interface{}

// List is a helper type for building lists for encoding.
type List []interface{}

// GetString extracts a string value from a decoded dict.
func GetString(dict map[string]interface{}, key string) (string, bool) {
	v, ok := dict[key]
	if !ok {
		return "", false
	}
	switch val := v.(type) {
	case []byte:
		return string(val), true
	case string:
		return val, true
	default:
		return "", false
	}
}

// GetBytes extracts a byte slice value from a decoded dict.
func GetBytes(dict map[string]interface{}, key string) ([]byte, bool) {
	v, ok := dict[key]
	if !ok {
		return nil, false
	}
	switch val := v.(type) {
	case []byte:
		return val, true
	case string:
		return []byte(val), true
	default:
		return nil, false
	}
}

// GetInt extracts an integer value from a decoded dict.
func GetInt(dict map[string]interface{}, key string) (int64, bool) {
	v, ok := dict[key]
	if !ok {
		return 0, false
	}
	switch val := v.(type) {
	case int64:
		return val, true
	case int:
		return int64(val), true
	default:
		return 0, false
	}
}

// GetList extracts a list value from a decoded dict.
func GetList(dict map[string]interface{}, key string) ([]interface{}, bool) {
	v, ok := dict[key]
	if !ok {
		return nil, false
	}
	list, ok := v.([]interface{})
	return list, ok
}

// GetDict extracts a dictionary value from a decoded dict.
func GetDict(dict map[string]interface{}, key string) (map[string]interface{}, bool) {
	v, ok := dict[key]
	if !ok {
		return nil, false
	}
	dict2, ok := v.(map[string]interface{})
	return dict2, ok
}
