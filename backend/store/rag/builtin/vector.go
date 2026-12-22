package builtin

import (
	"encoding/binary"
	"errors"
	"math"
)

// EncodeVector stores a vector as little-endian float32, the format of the
// rag_chunks.embedding column.
func EncodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

// DecodeVector is the inverse of EncodeVector.
func DecodeVector(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, errors.New("embedding blob length is not a multiple of 4")
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v, nil
}

// Normalize scales v to unit length in place and reports whether it was
// non-zero and finite.
func Normalize(v []float32) bool {
	var sum float64
	for _, f := range v {
		sum += float64(f) * float64(f)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return false
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return true
}

// Cosine of two vectors of the same length.
func Cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// qvec is a unit vector quantized to int8 with one scale per vector; it is
// what the in-memory index keeps (a quarter of float32). The cosine of two
// unit vectors is dot(a.q, b.q) * a.scale * b.scale.
type qvec struct {
	q     []int8
	scale float32
}

func quantize(unit []float32) qvec {
	var maxAbs float32
	for _, f := range unit {
		if f < 0 {
			f = -f
		}
		if f > maxAbs {
			maxAbs = f
		}
	}
	out := qvec{q: make([]int8, len(unit))}
	if maxAbs == 0 {
		return out
	}
	s := 127 / maxAbs
	for i, f := range unit {
		out.q[i] = int8(math.Round(float64(f * s)))
	}
	out.scale = maxAbs / 127
	return out
}

// dotInt8 is the hot loop of the vector search.
func dotInt8(a, b []int8) int32 {
	var s0, s1, s2, s3 int32
	n := len(a)
	b = b[:n]
	i := 0
	for ; i+4 <= n; i += 4 {
		s0 += int32(a[i]) * int32(b[i])
		s1 += int32(a[i+1]) * int32(b[i+1])
		s2 += int32(a[i+2]) * int32(b[i+2])
		s3 += int32(a[i+3]) * int32(b[i+3])
	}
	for ; i < n; i++ {
		s0 += int32(a[i]) * int32(b[i])
	}
	return s0 + s1 + s2 + s3
}

func (a qvec) cosine(b qvec) float64 {
	return float64(dotInt8(a.q, b.q)) * float64(a.scale) * float64(b.scale)
}
