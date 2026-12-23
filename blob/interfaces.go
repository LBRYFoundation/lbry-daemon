package blob

type BlobManager interface {
	Clean() bool
	Get(string) ([]byte, bool)
	Reflect([]string) []string
	ReflectAll() bool
	Set(string, []byte, bool) error
}
