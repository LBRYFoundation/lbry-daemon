package blob

type BlobManager interface {
	Delete(string) error
	Get(string) []byte
	Has(string) bool
	List() []string
	Set(string, []byte) error
}
