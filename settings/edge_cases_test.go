package settings

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestInitializeConfiguration(t *testing.T) {
	t.Run("valid directory", func(t *testing.T) {
		dataDir := t.TempDir()
		setTestEnv(t, map[string]string{"LBRY_DATA_DIR": dataDir})
		c := InitializeConfiguration()
		if got := c.Get("data_dir"); got != dataDir {
			t.Errorf("data_dir = %v, want %v", got, dataDir)
		}
	})
	t.Run("bad settings file falls back to defaults", func(t *testing.T) {
		dataDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dataDir, settingsFileName), []byte("{bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		setTestEnv(t, map[string]string{"LBRY_DATA_DIR": dataDir})
		c := InitializeConfiguration()
		if c.Get("save_files") != false || c.Get("data_dir") != dataDir {
			t.Error("InitializeConfiguration did not return usable defaults")
		}
	})
}

func TestRealEnvironment(t *testing.T) {
	env := realEnvironment(runtime.GOOS)
	if env.goos != runtime.GOOS {
		t.Errorf("goos = %q, want %q", env.goos, runtime.GOOS)
	}
	path := filepath.Join(t.TempDir(), "file")
	if env.exists(path) {
		t.Error("exists reported a missing file as present")
	}
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !env.exists(path) {
		t.Error("exists did not see a file")
	}
	if data, err := env.readFile(path); err != nil || string(data) != "data" {
		t.Errorf("readFile = %q, %v", data, err)
	}
}

func TestParentIsNotDirectoryBranches(t *testing.T) {
	// A path with an invalid character gives a stat error that is not "not exist".
	invalid := filepath.Join(t.TempDir(), "bad\x00name", "file")
	if parentIsNotDirectory(invalid) {
		t.Error("an invalid path must not be reported as a non-directory parent")
	}

	if runtime.GOOS == "windows" {
		// Find a drive letter that does not exist so the walk reaches the volume root.
		for c := byte('Z'); c >= 'A'; c-- {
			root := string([]byte{c}) + `:\`
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				continue
			}
			if parentIsNotDirectory(filepath.Join(root, "missing", "file")) {
				t.Error("a missing drive root must not be reported as a non-directory parent")
			}
			return
		}
		t.Skip("no unused drive letter found")
	}
}

func TestLoadReadErrorOtherThanMissing(t *testing.T) {
	env, dataDir := testEnv(t)
	if err := os.Mkdir(filepath.Join(dataDir, settingsFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(env); err == nil || !strings.Contains(err.Error(), "reading") {
		t.Errorf("Open error = %v, want a read error", err)
	}
}

func TestLoadCorruptFileRenameError(t *testing.T) {
	env, dataDir := testEnv(t)
	path := filepath.Join(dataDir, settingsFileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := path + ".bad"
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(env); err == nil || !strings.Contains(err.Error(), "could not be moved aside") {
		t.Errorf("Open error = %v, want a move-aside error", err)
	}
}

func TestLoadUnmarshalableRawValue(t *testing.T) {
	env, dataDir := testEnv(t)
	body := `{"blob_storage_limit": 1e1000, "save_files": true}`
	if err := os.WriteFile(filepath.Join(dataDir, settingsFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Open(env)
	if err == nil || !strings.Contains(err.Error(), "ignored invalid values") {
		t.Errorf("Open error = %v, want an ignored-values error", err)
	}
	if c.Get("save_files") != true {
		t.Error("valid values must still load")
	}
	if c.Get("blob_storage_limit") != 0 {
		t.Error("invalid value must fall back to its default")
	}
}

func TestSetAndClearRollBackExistingOverride(t *testing.T) {
	env, dataDir := testEnv(t)
	c := openOK(t, env)
	if _, err := c.Set("save_files", true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, settingsFileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Set("save_files", false); err == nil {
		t.Fatal("expected Set to fail when the settings path is a directory")
	}
	if c.Get("save_files") != true {
		t.Error("a failed Set must restore the previous override")
	}
	if _, err := c.Clear("save_files"); err == nil {
		t.Fatal("expected Clear to fail when the settings path is a directory")
	}
	if c.Get("save_files") != true {
		t.Error("a failed Clear must restore the previous override")
	}
}

func TestParseJSONStringInvalidStarts(t *testing.T) {
	for _, input := range []string{"[not json", "{bad"} {
		if got := parseJSONString(input); got != input {
			t.Errorf("parseJSONString(%q) = %#v, want original", input, got)
		}
	}
}

func TestSaveMarshalError(t *testing.T) {
	s := &Store{
		path:      filepath.Join(t.TempDir(), settingsFileName),
		overrides: map[string]any{"bad": make(chan int)},
	}
	if err := s.save(); err == nil || !strings.Contains(err.Error(), "encoding settings") {
		t.Errorf("save error = %v, want an encoding error", err)
	}
}

func TestSaveCreateTempErrorAtPathLimit(t *testing.T) {
	dir := nearPathLimitDir(t)
	s := &Store{
		path:      filepath.Join(dir, settingsFileName),
		overrides: map[string]any{"save_files": true},
	}
	if err := s.save(); err == nil || !strings.Contains(err.Error(), "writing settings") {
		t.Errorf("save error = %v, want a writing error", err)
	}
}

// nearPathLimitDir returns an existing directory whose path is so close to the OS path limit that a
// temporary file name cannot be created inside it.
func nearPathLimitDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for {
		next := filepath.Join(dir, strings.Repeat("a", 100))
		if err := os.Mkdir(next, 0o700); err != nil {
			break
		}
		dir = next
	}
	for n := 99; n >= 1; n-- {
		next := filepath.Join(dir, strings.Repeat("b", n))
		if err := os.Mkdir(next, 0o700); err == nil {
			return next
		}
	}
	t.Skip("could not build a path near the OS limit")
	return ""
}

func TestSaveWriteSyncCloseErrors(t *testing.T) {
	t.Run("write error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), settingsFileName)
		restore := installCreateTempHook(t, tempFailureWrite)
		defer restore()
		s := &Store{path: path, overrides: map[string]any{"save_files": true}}
		err := s.save()
		if err == nil || !strings.Contains(err.Error(), "writing settings") {
			t.Errorf("save error = %v, want a writing error", err)
		}
	})
	t.Run("sync error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), settingsFileName)
		restore := installCreateTempHook(t, tempFailureSync)
		defer restore()
		s := &Store{path: path, overrides: map[string]any{"save_files": true}}
		err := s.save()
		if err == nil || !strings.Contains(err.Error(), "writing settings") {
			t.Errorf("save error = %v, want a writing error", err)
		}
	})
	t.Run("close error", func(t *testing.T) {
		if !supportsProtectedHandle {
			t.Skip("this platform cannot make a file handle fail to close")
		}
		path := filepath.Join(t.TempDir(), settingsFileName)
		restore := installCreateTempHook(t, tempFailureClose)
		defer restore()
		s := &Store{path: path, overrides: map[string]any{"save_files": true}}
		err := s.save()
		if err == nil || !strings.Contains(err.Error(), "writing settings") {
			t.Errorf("save error = %v, want a writing error", err)
		}
	})
}

type tempFailureMode int

const (
	tempFailureOff tempFailureMode = iota
	tempFailureWrite
	tempFailureSync
	tempFailureClose
)

var fakeCreateTempState struct {
	mode     tempFailureMode
	count    int
	cleanups []func()
	paths    []string
}

// fakeCreateTemp is the replacement installed over os.CreateTemp by installCreateTempHook.
func fakeCreateTemp(dir, pattern string) (*os.File, error) {
	state := &fakeCreateTempState
	state.count++
	switch state.mode {
	case tempFailureWrite:
		path := filepath.Join(dir, fmt.Sprintf("fake-write-%d.tmp", state.count))
		return openWriteFailingFile(path)
	case tempFailureSync:
		if runtime.GOOS == "windows" {
			return os.OpenFile(`\\.\NUL`, os.O_RDWR, 0)
		}
		return os.OpenFile("/dev/null", os.O_RDWR, 0)
	case tempFailureClose:
		path := filepath.Join(dir, fmt.Sprintf("fake-close-%d.tmp", state.count))
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		cleanup := protectHandle(f)
		if cleanup == nil {
			f.Close()
			os.Remove(path)
			return nil, fmt.Errorf("could not protect temporary handle")
		}
		state.cleanups = append(state.cleanups, cleanup)
		state.paths = append(state.paths, path)
		return f, nil
	}
	return nil, fmt.Errorf("unexpected CreateTemp hook mode")
}

// installCreateTempHook redirects os.CreateTemp to fakeCreateTemp until the returned function is
// called. Save creates its temporary file through os.CreateTemp, and some of its error paths can
// only be reached when creating, writing, syncing or closing that file fails.
func installCreateTempHook(t *testing.T, mode tempFailureMode) func() {
	t.Helper()
	if !codePatchingSupported {
		t.Skip("runtime code patching is not supported on this platform")
	}
	target := reflect.ValueOf(os.CreateTemp).Pointer()
	hook := reflect.ValueOf(fakeCreateTemp).Pointer()
	var replacement [13]byte
	replacement[0] = 0x49 // MOV R11, imm64 (does not clobber the string arguments in RAX/RBX/RCX/RDI)
	replacement[1] = 0xbb
	binary.LittleEndian.PutUint64(replacement[2:10], uint64(hook))
	replacement[10] = 0x41 // JMP R11
	replacement[11] = 0xff
	replacement[12] = 0xe3
	restoreCode := patchCode(target, replacement[:])
	if restoreCode == nil {
		t.Skip("could not patch os.CreateTemp on this platform")
	}
	fakeCreateTempState = struct {
		mode     tempFailureMode
		count    int
		cleanups []func()
		paths    []string
	}{mode: mode}
	return func() {
		restoreCode()
		fakeCreateTempState.mode = tempFailureOff
		for _, cleanup := range fakeCreateTempState.cleanups {
			cleanup()
		}
		for _, path := range fakeCreateTempState.paths {
			_ = os.Remove(path)
		}
		fakeCreateTempState.cleanups = nil
		fakeCreateTempState.paths = nil
	}
}

func TestLinuxDownloadDirFallback(t *testing.T) {
	setTestEnv(t, map[string]string{"XDG_DOWNLOAD_DIR": "/fallback/downloads"})
	env := Environment{
		goos:     "linux",
		home:     "/home/u",
		exists:   func(string) bool { return false },
		readFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
	}
	if _, _, dl := defaultDirs(env); dl != "/fallback/downloads" {
		t.Errorf("download dir = %q, want fallback", dl)
	}
}

func TestInvalidValueErrorMessage(t *testing.T) {
	err := &InvalidValueError{Setting: "save_files", Reason: "must be a true/false value."}
	if got := err.Error(); got != "Setting 'save_files' must be a true/false value." {
		t.Errorf("Error() = %q", got)
	}
}

func TestCoerceAdditionalBranches(t *testing.T) {
	def := func(name string) *Definition { return definitionsByName[name] }
	intDef := def("blob_storage_limit")
	floatDef := def("download_timeout")
	boolDef := def("save_files")
	stringsDef := def("wallets")
	serversDef := def("lbryum_servers")
	choiceDef := def("coin_selection_strategy")
	feeDef := def("max_key_fee")

	t.Run("choice not a string", func(t *testing.T) {
		if _, err := coerce(choiceDef, 5); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("int kinds", func(t *testing.T) {
		if v, err := coerce(intDef, int64(7)); err != nil || v != 7 {
			t.Errorf("int64: %#v, %v", v, err)
		}
		if v, err := coerce(intDef, json.Number("12")); err != nil || v != 12 {
			t.Errorf("json.Number: %#v, %v", v, err)
		}
		if _, err := coerce(intDef, json.Number("1.5")); err == nil {
			t.Error("a fractional json.Number must fail")
		}
	})
	t.Run("float kinds", func(t *testing.T) {
		if v, err := coerce(floatDef, int64(3)); err != nil || v != 3.0 {
			t.Errorf("int64: %#v, %v", v, err)
		}
		if v, err := coerce(floatDef, json.Number("2.5")); err != nil || v != 2.5 {
			t.Errorf("json.Number: %#v, %v", v, err)
		}
		if _, err := coerce(floatDef, json.Number("bad")); err == nil {
			t.Error("a bad json.Number must fail")
		}
		if _, err := coerce(floatDef, true); err == nil {
			t.Error("a bool must fail")
		}
	})
	t.Run("bool string true", func(t *testing.T) {
		if v, err := coerce(boolDef, " TRUE "); err != nil || v != true {
			t.Errorf("result = %#v, %v", v, err)
		}
	})
	t.Run("strings variants", func(t *testing.T) {
		if v, err := coerce(stringsDef, []string{"a", "b"}); err != nil || !reflect.DeepEqual(v, []string{"a", "b"}) {
			t.Errorf("[]string: %#v, %v", v, err)
		}
		if _, err := coerce(stringsDef, 5); err == nil {
			t.Error("a non-list must fail")
		}
	})
	t.Run("servers variants", func(t *testing.T) {
		if v, err := coerce(serversDef, []string{"h.example:1"}); err != nil ||
			!reflect.DeepEqual(v, []Server{{"h.example", 1}}) {
			t.Errorf("[]string: %#v, %v", v, err)
		}
		want := []Server{{"h.example", 2}}
		if v, err := coerce(serversDef, want); err != nil || !reflect.DeepEqual(v, want) {
			t.Errorf("[]Server: %#v, %v", v, err)
		}
		if _, err := coerce(serversDef, 5); err == nil {
			t.Error("a non-list must fail")
		}
	})
	t.Run("unsupported kind", func(t *testing.T) {
		if _, err := coerce(&Definition{name: "x", kind: kind(999)}, "x"); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("parseServer branches", func(t *testing.T) {
		if _, err := parseServer([]any{"only-host"}); err == nil {
			t.Error("a pair with one item must fail")
		}
		if _, err := parseServer([]any{5, float64(1)}); err == nil {
			t.Error("a non-string host must fail")
		}
		if _, err := parseServer([]any{"h", "not-a-port"}); err == nil {
			t.Error("a non-number port must fail")
		}
		if _, err := parseServer([]any{"h", 1.5}); err == nil {
			t.Error("a fractional port must fail")
		}
		if _, err := parseServer(5); err == nil {
			t.Error("an unsupported server type must fail")
		}
	})
	t.Run("max key fee branches", func(t *testing.T) {
		if _, err := coerce(feeDef, map[string]any{"amount": 1.0, "currency": 2}); err == nil {
			t.Error("a non-string currency must fail")
		}
		if _, err := coerce(feeDef, map[string]any{"amount": "abc", "currency": "usd"}); err == nil {
			t.Error("a non-decimal amount must fail")
		}
		if _, err := coerce(feeDef, map[string]any{"amount": 1.0}); err == nil {
			t.Error("a missing currency must fail")
		}
		if _, err := coerce(feeDef, map[string]any{"amount": 1.0, "x": 1}); err == nil {
			t.Error("a map without a currency must fail")
		}
		if _, err := coerce(feeDef, "5 usd extra"); err == nil {
			t.Error("a string with too many fields must fail")
		}
		if v, err := coerce(feeDef, []any{"null"}); err != nil || v != nil {
			t.Errorf("array null = %#v, %v", v, err)
		}
		if v, err := coerce(feeDef, []any{float64(3), "usd"}); err != nil ||
			!reflect.DeepEqual(v, map[string]any{"currency": "USD", "amount": 3.0}) {
			t.Errorf("array fee = %#v, %v", v, err)
		}
		if _, err := coerce(feeDef, []any{1}); err == nil {
			t.Error("an array of the wrong length must fail")
		}
		if _, err := coerce(feeDef, true); err == nil {
			t.Error("an unsupported fee type must fail")
		}
	})
}
