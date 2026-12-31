package blob

import (
	"testing"
	"time"
)

func TestBlobManagersStat(t *testing.T) {
	for _, factory := range blobManagers {
		t.Run(factory.name, func(t *testing.T) {
			manager := factory.open(t)
			stat, can := manager.(interface {
				Stat(blobHash string) (int64, time.Time, bool)
			})
			if !can {
				t.Fatal("the blob manager has no Stat")
			}
			hash := testBlobHash("a")
			if err := manager.Set(hash, []byte("12345")); err != nil {
				t.Fatal(err)
			}
			if size, _, ok := stat.Stat(hash); !ok || size != 5 {
				t.Errorf("Stat = %d, %v", size, ok)
			}
			if _, _, ok := stat.Stat(testBlobHash("b")); ok {
				t.Error("a blob that is not there has a size")
			}
			if _, _, ok := stat.Stat("../" + hash); ok {
				t.Error("a name that is not a hash has a size")
			}
		})
	}
}
