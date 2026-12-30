package benchmark

const goldenGamma uint32 = 0x9e3779b9

// ProductStream is one user's mix32-counter-v1 product ID stream.
type ProductStream struct {
	state uint32
	count uint64
}

// NewProductStream returns the independent stream for one user.
func NewProductStream(seed uint32, userIndex, productCount int) *ProductStream {
	return &ProductStream{
		state: mix32(seed + goldenGamma*(uint32(userIndex)+1)),
		count: uint64(productCount),
	}
}

// Next returns the next product ID in 1..productCount.
func (s *ProductStream) Next() int {
	s.state += goldenGamma
	return 1 + int(uint64(mix32(s.state))*s.count>>32)
}

func mix32(x uint32) uint32 {
	x = (x ^ x>>16) * 0x7feb352d
	x = (x ^ x>>15) * 0x846ca68b
	return x ^ x>>16
}
