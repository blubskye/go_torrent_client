package bencode

import (
	"bytes"
	"reflect"
	"testing"
)

func TestDecodeInteger(t *testing.T) {
	tests := []struct {
		input    string
		expected int64
		wantErr  bool
	}{
		{"i42e", 42, false},
		{"i0e", 0, false},
		{"i-42e", -42, false},
		{"i1234567890e", 1234567890, false},
		{"i00e", 0, true},   // Leading zero
		{"i-0e", 0, true},   // Negative zero
		{"i03e", 0, true},   // Leading zero
		{"ie", 0, true},     // Empty
		{"i12", 0, true},    // No terminator
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := Unmarshal([]byte(tt.input))
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error for input %q", tt.input)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if result.(int64) != tt.expected {
				t.Errorf("got %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestDecodeString(t *testing.T) {
	tests := []struct {
		input    string
		expected string
		wantErr  bool
	}{
		{"4:spam", "spam", false},
		{"0:", "", false},
		{"5:hello", "hello", false},
		{"10:0123456789", "0123456789", false},
		{"3:ab", "", true},  // Not enough data
		{"-1:x", "", true},  // Negative length
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := Unmarshal([]byte(tt.input))
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error for input %q", tt.input)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if string(result.([]byte)) != tt.expected {
				t.Errorf("got %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestDecodeList(t *testing.T) {
	tests := []struct {
		input    string
		expected []interface{}
		wantErr  bool
	}{
		{"le", []interface{}{}, false},
		{"l4:spami42ee", []interface{}{[]byte("spam"), int64(42)}, false},
		{"li1ei2ei3ee", []interface{}{int64(1), int64(2), int64(3)}, false},
		{"lli1eee", []interface{}{[]interface{}{int64(1)}}, false}, // Nested list
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result, err := Unmarshal([]byte(tt.input))
			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error for input %q", tt.input)
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			list := result.([]interface{})
			if len(list) != len(tt.expected) {
				t.Errorf("length mismatch: got %d, want %d", len(list), len(tt.expected))
				return
			}
			for i, v := range list {
				if !deepEqual(v, tt.expected[i]) {
					t.Errorf("element %d: got %v, want %v", i, v, tt.expected[i])
				}
			}
		})
	}
}

func TestDecodeDict(t *testing.T) {
	input := "d3:bar4:spam3:fooi42ee"
	result, err := Unmarshal([]byte(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	dict := result.(map[string]interface{})
	if string(dict["bar"].([]byte)) != "spam" {
		t.Errorf("bar: got %q, want %q", dict["bar"], "spam")
	}
	if dict["foo"].(int64) != 42 {
		t.Errorf("foo: got %v, want %v", dict["foo"], 42)
	}
}

func TestMarshal(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		expected string
	}{
		{"integer", int64(42), "i42e"},
		{"negative", int64(-42), "i-42e"},
		{"zero", int64(0), "i0e"},
		{"string", "spam", "4:spam"},
		{"bytes", []byte("hello"), "5:hello"},
		{"empty_string", "", "0:"},
		{"list", []interface{}{int64(1), "two"}, "li1e3:twoe"},
		{"empty_list", []interface{}{}, "le"},
		{"dict", map[string]interface{}{"a": int64(1), "b": "two"}, "d1:ai1e1:b3:twoe"},
		{"empty_dict", map[string]interface{}{}, "de"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := Marshal(tt.input)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(result) != tt.expected {
				t.Errorf("got %q, want %q", string(result), tt.expected)
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	original := map[string]interface{}{
		"announce": []byte("http://tracker.example.com/announce"),
		"info": map[string]interface{}{
			"name":         []byte("test.txt"),
			"piece length": int64(262144),
			"length":       int64(1024),
		},
	}

	encoded, err := Marshal(original)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	decoded, err := Unmarshal(encoded)
	if err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	dict := decoded.(map[string]interface{})
	announce, _ := GetString(dict, "announce")
	if announce != "http://tracker.example.com/announce" {
		t.Errorf("announce mismatch: got %q", announce)
	}

	info, _ := GetDict(dict, "info")
	name, _ := GetString(info, "name")
	if name != "test.txt" {
		t.Errorf("name mismatch: got %q", name)
	}
}

func TestHelperFunctions(t *testing.T) {
	dict := map[string]interface{}{
		"str":  []byte("hello"),
		"num":  int64(42),
		"list": []interface{}{int64(1), int64(2)},
		"dict": map[string]interface{}{"nested": []byte("value")},
	}

	if s, ok := GetString(dict, "str"); !ok || s != "hello" {
		t.Errorf("GetString failed: got %q, %v", s, ok)
	}

	if n, ok := GetInt(dict, "num"); !ok || n != 42 {
		t.Errorf("GetInt failed: got %d, %v", n, ok)
	}

	if l, ok := GetList(dict, "list"); !ok || len(l) != 2 {
		t.Errorf("GetList failed: got %v, %v", l, ok)
	}

	if d, ok := GetDict(dict, "dict"); !ok || len(d) != 1 {
		t.Errorf("GetDict failed: got %v, %v", d, ok)
	}

	// Test missing keys
	if _, ok := GetString(dict, "missing"); ok {
		t.Errorf("GetString should return false for missing key")
	}
}

func deepEqual(a, b interface{}) bool {
	switch av := a.(type) {
	case []byte:
		bv, ok := b.([]byte)
		if !ok {
			return false
		}
		return bytes.Equal(av, bv)
	case int64:
		bv, ok := b.(int64)
		if !ok {
			return false
		}
		return av == bv
	case []interface{}:
		bv, ok := b.([]interface{})
		if !ok {
			return false
		}
		if len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !deepEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}
