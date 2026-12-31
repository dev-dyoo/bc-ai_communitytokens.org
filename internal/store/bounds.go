package store

// MaxModelName is the most characters of a model's name that a row keeps. A computer's card holds no
// longer one and a call may name none (ADR 0110), so the cut here is for a caller of this package that
// forgets both.
const MaxModelName = 200

// FirstRunes is s up to its first n characters, whole ones.
func FirstRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for at := range s {
		if n == 0 {
			return s[:at]
		}
		n--
	}
	return s
}
