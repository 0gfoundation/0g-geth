package vm

import (
	"encoding/binary"
	"unicode/utf8"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

// hasCanonicalWords reports whether the values in ABI-encoded data use canonical
// padding: the 12 high-order bytes of every address are zero and every string is
// valid UTF-8. abi.Arguments.Unpack does not enforce either rule.
//
// Offsets that are unusual but resolvable, as well as trailing data, are valid
// input and are deliberately not checked.
//
// The data must already have been decoded successfully with the same arguments;
// that is what guarantees all offsets and lengths read below are in bounds.
func hasCanonicalWords(args abi.Arguments, data []byte) bool {
	types := make([]*abi.Type, len(args))
	for i := range args {
		types[i] = &args[i].Type
	}
	return canonicalSequence(types, data)
}

// canonicalSequence checks consecutive values whose heads start at data[0] and
// whose offsets are relative to data[0].
func canonicalSequence(types []*abi.Type, data []byte) bool {
	head := 0
	for _, t := range types {
		if !canonicalValue(t, data, head) {
			return false
		}
		head += headSize(t)
	}
	return true
}

func canonicalValue(t *abi.Type, data []byte, head int) bool {
	body := data[head:]
	if isDynamic(t) {
		body = data[readOffset(data[head:]):]
	}
	switch t.T {
	case abi.AddressTy:
		for _, b := range body[:12] {
			if b != 0 {
				return false
			}
		}
		return true
	case abi.StringTy:
		return utf8.Valid(body[32 : 32+readOffset(body)])
	case abi.TupleTy:
		return canonicalSequence(t.TupleElems, body)
	case abi.ArrayTy:
		return canonicalSequence(repeatType(t.Elem, t.Size), body)
	case abi.SliceTy:
		return canonicalSequence(repeatType(t.Elem, readOffset(body)), body[32:])
	default:
		// Integer ranges are enforced by the decoder and bytes have no invalid values.
		return true
	}
}

// readOffset reads an offset or length word that the decoder has already bounded
// by the size of the input.
func readOffset(word []byte) int {
	return int(binary.BigEndian.Uint64(word[24:32]))
}

func repeatType(t *abi.Type, n int) []*abi.Type {
	types := make([]*abi.Type, n)
	for i := range types {
		types[i] = t
	}
	return types
}

func isDynamic(t *abi.Type) bool {
	switch t.T {
	case abi.StringTy, abi.BytesTy, abi.SliceTy:
		return true
	case abi.ArrayTy:
		return isDynamic(t.Elem)
	case abi.TupleTy:
		for _, elem := range t.TupleElems {
			if isDynamic(elem) {
				return true
			}
		}
	}
	return false
}

// headSize returns the number of bytes a value occupies in the head of its
// enclosing sequence.
func headSize(t *abi.Type) int {
	if isDynamic(t) {
		return 32
	}
	switch t.T {
	case abi.ArrayTy:
		return t.Size * headSize(t.Elem)
	case abi.TupleTy:
		size := 0
		for _, elem := range t.TupleElems {
			size += headSize(elem)
		}
		return size
	}
	return 32
}
