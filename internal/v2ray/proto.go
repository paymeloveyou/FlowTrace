package v2ray

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// What follows is as much of protobuf and of gRPC as StatsService/QueryStats
// takes, written out by hand: the messages are three fields, and the
// libraries that generate them are not worth carrying for that.
//
//	message QueryStatsRequest  { string pattern = 1; bool reset = 2; }
//	message QueryStatsResponse { repeated Stat stat = 1; }
//	message Stat               { string name = 1; int64 value = 2; }

// stat is one counter of the kernel's.
type stat struct {
	Name  string
	Value int64
}

// The wire types of protobuf.
const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

var errTruncated = errors.New("protobuf message cut short")

// encodeQueryStatsRequest is a QueryStatsRequest on the wire. A field at
// its zero value is left out, as proto3 does: every counter, not reset, is
// no bytes at all.
func encodeQueryStatsRequest(pattern string, reset bool) []byte {
	b := []byte{}
	if pattern != "" {
		b = append(b, 1<<3|wireBytes)
		b = binary.AppendUvarint(b, uint64(len(pattern)))
		b = append(b, pattern...)
	}
	if reset {
		b = append(b, 2<<3|wireVarint, 1)
	}
	return b
}

// decodeQueryStatsResponse reads the counters of a QueryStatsResponse.
func decodeQueryStatsResponse(b []byte) ([]stat, error) {
	var stats []stat
	for len(b) > 0 {
		field, wire, val, rest, err := readField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if field != 1 || wire != wireBytes {
			continue // a field of a later version
		}
		s, err := decodeStat(val)
		if err != nil {
			return nil, err
		}
		stats = append(stats, s)
	}
	return stats, nil
}

func decodeStat(b []byte) (stat, error) {
	var s stat
	for len(b) > 0 {
		field, wire, val, rest, err := readField(b)
		if err != nil {
			return stat{}, err
		}
		b = rest
		switch {
		case field == 1 && wire == wireBytes:
			s.Name = string(val)
		case field == 2 && wire == wireVarint:
			// A value of zero is not on the wire at all.
			n, _ := binary.Uvarint(val)
			s.Value = int64(n)
		}
	}
	return s, nil
}

// readField takes one field off the front of a message: its number, its
// wire type and its value, which for a varint is the varint's own bytes.
// A field it does not know by its wire type is an error, as is one that
// ends after the message does.
func readField(b []byte) (field int, wire int, val, rest []byte, err error) {
	tag, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, nil, nil, errTruncated
	}
	b = b[n:]
	field, wire = int(tag>>3), int(tag&7)
	if field == 0 {
		return 0, 0, nil, nil, errors.New("protobuf field number 0")
	}
	size := 0
	switch wire {
	case wireVarint:
		if _, size = binary.Uvarint(b); size <= 0 {
			return 0, 0, nil, nil, errTruncated
		}
	case wireFixed64:
		size = 8
	case wireFixed32:
		size = 4
	case wireBytes:
		length, n := binary.Uvarint(b)
		if n <= 0 || length > uint64(len(b)-n) {
			return 0, 0, nil, nil, errTruncated
		}
		b, size = b[n:], int(length)
	default:
		return 0, 0, nil, nil, fmt.Errorf("protobuf wire type %d", wire)
	}
	if size > len(b) {
		return 0, 0, nil, nil, errTruncated
	}
	return field, wire, b[:size], b[size:], nil
}

// frameGRPC puts a message in a gRPC frame: a byte that says it is not
// compressed, its length in four, and the message.
func frameGRPC(msg []byte) []byte {
	b := make([]byte, 5, 5+len(msg))
	binary.BigEndian.PutUint32(b[1:], uint32(len(msg)))
	return append(b, msg...)
}

// unframeGRPC takes the message out of the one frame a unary call answers
// with. FlowTrace asks for no compression, and reads none.
func unframeGRPC(b []byte) ([]byte, error) {
	if len(b) < 5 {
		return nil, fmt.Errorf("gRPC frame of %d bytes, shorter than its header", len(b))
	}
	if b[0] != 0 {
		return nil, fmt.Errorf("gRPC frame is compressed (flag %d)", b[0])
	}
	n := binary.BigEndian.Uint32(b[1:5])
	if uint64(n) != uint64(len(b)-5) {
		return nil, fmt.Errorf("gRPC frame says %d bytes and holds %d", n, len(b)-5)
	}
	return b[5:], nil
}
