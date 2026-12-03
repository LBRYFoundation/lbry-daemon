package stream

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	mathrand "math/rand"
	"os"
	"path/filepath"
	"testing"

	"lbry/daemon/blob"
)

// A stream descriptor from the network (the one of a public claim, 288 blobs), which was made by lbry-sdk.
func realDescriptor(t *testing.T) ([]byte, []descriptorBlob, *blob.StreamDescriptor) {
	t.Helper()
	raw, err := os.ReadFile("testdata/real.sd")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := blob.ParseDescriptor(raw)
	if err != nil {
		t.Fatal(err)
	}
	var blobs []descriptorBlob
	for _, b := range parsed.Blobs {
		blobs = append(blobs, descriptorBlob{b.BlobHash, b.BlobNum, b.IV, b.Length})
	}
	return raw, blobs, parsed
}

func TestStreamHashAndJSONAreWhatLbrySdkMakes(t *testing.T) {
	raw, blobs, parsed := realDescriptor(t)
	if got := streamHash(parsed.StreamName, parsed.Key, parsed.SuggestedFileName, blobs); got != parsed.StreamHash {
		t.Fatalf("the stream hash is %s, the real one %s", got, parsed.StreamHash)
	}
	if again := descriptorJSON(parsed.StreamName, parsed.Key, parsed.SuggestedFileName, blobs); !bytes.Equal(again, raw) {
		t.Errorf("the descriptor is not written as lbry-sdk writes it:\n%.300s\n%.300s", again, raw)
	}
	if sha384Hex(raw) != "7bb0919e81e1e602720a8862ab48c81cf307a98cef70a69d792d38274746c447183826dd19e5e285043c36f71a3d1b1c" {
		t.Error("the hash of the descriptor is not the one the claim names")
	}
}

func writeFile(t *testing.T, size int) (string, []byte) {
	t.Helper()
	content := make([]byte, size)
	mathrand.New(mathrand.NewSource(1)).Read(content)
	path := filepath.Join(t.TempDir(), "My Video.mp4")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, content
}

func TestCreateFromFileMakesAStreamThatReadsBack(t *testing.T) {
	// Two blobs and a bit: the first two are full.
	path, content := writeFile(t, 2*(MaxBlobSize-1)+1234)
	blobs := map[string][]byte{}
	var descriptor []byte
	created, err := CreateFromFile(path, func(hash string, data []byte, isDescriptor bool) error {
		blobs[hash] = data
		if isDescriptor {
			descriptor = data
		}
		return nil
	}, mathrand.New(mathrand.NewSource(2)))
	if err != nil {
		t.Fatal(err)
	}
	if created.BlobCount != 3 || created.Size != int64(len(content)) || created.FileName != "My Video.mp4" || created.MediaType != "video/mp4" {
		t.Fatalf("%+v", created)
	}
	if sha384Hex(descriptor) != created.SDHash {
		t.Error("the descriptor does not have the hash it was given")
	}
	if sha384Hex(content) != hex.EncodeToString(created.FileHash) {
		t.Error("the file hash is wrong")
	}

	parsed, err := blob.ParseDescriptor(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	var pieces []descriptorBlob
	for _, b := range parsed.Blobs {
		pieces = append(pieces, descriptorBlob{b.BlobHash, b.BlobNum, b.IV, b.Length})
	}
	if streamHash(parsed.StreamName, parsed.Key, parsed.SuggestedFileName, pieces) != parsed.StreamHash {
		t.Error("the stream hash does not hold")
	}
	if name, _ := hex.DecodeString(parsed.SuggestedFileName); string(name) != "My Video.mp4" {
		t.Errorf("name %q", name)
	}
	var read []byte
	for _, b := range parsed.ContentBlobs() {
		data := blobs[b.BlobHash]
		if len(data) != b.Length || sha384Hex(data) != b.BlobHash {
			t.Fatalf("blob %d: %d bytes, hash %s", b.BlobNum, len(data), sha384Hex(data))
		}
		plain, err := blob.DecryptBlob(data, parsed.Key, b.IV)
		if err != nil {
			t.Fatal(err)
		}
		read = append(read, plain...)
	}
	if !bytes.Equal(read, content) {
		t.Error("the file is not what the blobs hold")
	}
	if len(parsed.Blobs) != 4 || parsed.Blobs[3].Length != 0 || parsed.Blobs[0].Length != MaxBlobSize {
		t.Errorf("blobs %+v", parsed.Blobs)
	}
	var generic map[string]any
	if json.Unmarshal(descriptor, &generic) != nil {
		t.Error("the descriptor is not JSON")
	}
}

func TestCreateFromFileIsRandomButOtherwiseTheSame(t *testing.T) {
	path, _ := writeFile(t, 5000)
	a, err := CreateFromFile(path, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := CreateFromFile(path, nil, nil)
	if a.SDHash == b.SDHash || !bytes.Equal(a.FileHash, b.FileHash) {
		t.Error("a stream has a key of its own, the file hash is the file's")
	}
}

func TestCreateFromFileRefuses(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	os.WriteFile(empty, nil, 0o600)
	for _, path := range []string{empty, dir, filepath.Join(dir, "missing")} {
		if _, err := CreateFromFile(path, nil, nil); err == nil {
			t.Errorf("%s was made into a stream", path)
		}
	}
}
