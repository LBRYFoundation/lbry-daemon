package wallet

import (
	"bytes"
	"testing"
)

func TestPushBytesLongerThan255(t *testing.T) {
	for _, length := range []int{0, 1, 75, 76, 255, 256, 1000, 8000} {
		data := bytes.Repeat([]byte{7}, length)
		pushed := pushBytes(data)
		// The same reading the script parser of the claims does.
		var got []byte
		switch {
		case pushed[0] < 0x4c:
			got = pushed[1:]
			if int(pushed[0]) != length {
				t.Errorf("%d: length %d", length, pushed[0])
			}
		case pushed[0] == 0x4c:
			got = pushed[2:]
			if int(pushed[1]) != length {
				t.Errorf("%d: length %d", length, pushed[1])
			}
		case pushed[0] == 0x4d:
			got = pushed[3:]
			if int(pushed[1])|int(pushed[2])<<8 != length {
				t.Errorf("%d: length %d", length, int(pushed[1])|int(pushed[2])<<8)
			}
		}
		if !bytes.Equal(got, data) {
			t.Errorf("%d: the data is not what was pushed", length)
		}
	}
}
