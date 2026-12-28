package dht

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestNodeIDIsTheSameAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "dht_node_id")
	first, err := LoadNodeID(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadNodeID(path)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("%x then %x", first, second)
	}
	if first == [HashSize]byte{} {
		t.Fatal("the ID is all zeros")
	}
}

func TestNodeIDFileIsPrivateAndLeavesNoTemporaryFile(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "dht_node_id")
	if _, err := LoadNodeID(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	entries, _ := os.ReadDir(directory)
	if len(entries) != 1 {
		t.Fatalf("files: %v", entries)
	}
}

func TestACorruptNodeIDFileGetsANewID(t *testing.T) {
	for name, content := range map[string]string{
		"not hex":   "this is not an id\n",
		"too short": "abcd\n",
		"empty":     "",
		"too long":  hex.EncodeToString(make([]byte, HashSize+1)),
	} {
		path := filepath.Join(t.TempDir(), "dht_node_id")
		os.WriteFile(path, []byte(content), 0o600)
		id, err := LoadNodeID(path)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		again, _ := LoadNodeID(path)
		if id != again {
			t.Errorf("%s: the new ID was not saved", name)
		}
	}
}

func TestAnExistingIDIsKept(t *testing.T) {
	want := bytes.Repeat([]byte{0xab}, HashSize)
	path := filepath.Join(t.TempDir(), "dht_node_id")
	os.WriteFile(path, []byte(hex.EncodeToString(want)+"\n"), 0o600)
	id, err := LoadNodeID(path)
	if err != nil || !bytes.Equal(id[:], want) {
		t.Fatalf("%x %v", id, err)
	}
}

func TestNewNodeWithIDUsesTheID(t *testing.T) {
	var id [HashSize]byte
	id[0] = 7
	node, err := NewNodeWithID(0, id)
	if err != nil || node.ID != id {
		t.Fatalf("%v %v", node, err)
	}
	if other, _ := NewNode(0); other.ID == id {
		t.Fatal("NewNode must still make a random ID")
	}
}

func TestDefaultNodeIDPathIsAFileNamedForIt(t *testing.T) {
	path, err := DefaultNodeIDPath()
	if err != nil || filepath.Base(path) != "dht_node_id" || !filepath.IsAbs(path) {
		t.Errorf("path %q, error %v", path, err)
	}
}
