package paper

// base45 encoding table (RFC 9039)
var b45tab = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZdeqp"

// Encode encodes bytes to base45 string per RFC 9039.
func Encode(b []byte) string {
	n := len(b)
	if n == 0 {
		return ""
	}

	var s string

	// Process full groups of 3 bytes -> 4 base45 digits
	// 45^4 = 4,100,625 > 2^24 = 16,777,216, so 3 bytes -> 4 base45 digits
	full := n / 3
	rem := n % 3

	for i := 0; i < full; i++ {
		v := uint32(b[i*3])<<16 | uint32(b[i*3+1])<<8 | uint32(b[i*3+2])
		// Extract 4 base45 digits from 24-bit value
		// Since 45^4 > 2^24, we can use integer division/modulo
		d1 := v / (45 * 45 * 45)  // v / 91125
		v %= 45 * 45 * 45
		d2 := v / (45 * 45)       // v / 2025
		v %= 45 * 45              // v / 45
		d3 := v / 45
		d4 := v % 45
		s += string(b45tab[d1]) + string(b45tab[d2]) + string(b45tab[d3]) + string(b45tab[d4])
	}

	// Handle remaining bytes
	switch rem {
	case 1:
		// 1 byte -> 2 base45 digits (45^2 = 2025 > 256)
		v := uint32(b[full*3])
		d1 := v / 45
		d2 := v % 45
		s += string(b45tab[d1]) + string(b45tab[d2])
	case 2:
		// 2 bytes -> 3 base45 digits (45^3 = 91125 > 65536)
		v := uint32(b[full*3])<<8 | uint32(b[full*3+1])
		d1 := v / (45 * 45)   // v / 2025
		v %= 45 * 45
		d2 := v / 45
		d3 := v % 45
		s += string(b45tab[d1]) + string(b45tab[d2]) + string(b45tab[d3])
	}

	return s
}
