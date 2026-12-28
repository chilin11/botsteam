package readbatch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestExecute(t *testing.T) {
	var req Request
	if err := json.Unmarshal([]byte(`{"files":[{"path":"a","ranges":[[4,5],[1,2],[2,3],[7,10]]},{"path":"b"},{"path":"a","ranges":[[2,2]]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	raw := "a\r\nb\nc\nd\ne\nf\n尾"
	resp, err := Execute(req, func(name string) ([]byte, error) {
		calls[name]++
		if name == "b" {
			return nil, errors.New("secret")
		}
		return []byte(raw), nil
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := resp.Items[0], resp.Items[1], resp.Items[2]
	if calls["a"] != 1 || calls["b"] != 1 || a.Index != 0 || b.Index != 1 || c.Index != 2 || a.TotalLines != 7 || a.Version != Version([]byte(raw)) || c.Version != a.Version || c.Ranges[0].Text != "b\n" || !reflect.DeepEqual(a.Ranges, []TextRange{{1, 5, "a\r\nb\nc\nd\ne\n"}, {7, 7, "尾"}}) {
		t.Fatalf("%+v %+v", resp, calls)
	}
	enc, _ := json.Marshal(resp)
	if len(enc) != resp.Bytes || resp.Truncated || b.ErrorCode != "read_failed" || strings.Contains(string(enc), "secret") {
		t.Fatal(string(enc))
	}
	if Version([]byte("abc")) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("version")
	}
}

func TestProtocol(t *testing.T) {
	for _, rs := range [][]Range{{}, {{0, 1}}, {{2, 1}}, make([]Range, 17)} {
		_, err := Execute(Request{Files: []FileSpec{{Path: "a"}, {Path: "b", Ranges: rs}}}, func(string) ([]byte, error) { t.Fatal("read before validation"); return nil, nil }, 0)
		if !errors.Is(err, ErrRequest) {
			t.Fatal(rs, err)
		}
	}
	for _, s := range []string{`[1,2,3]`, `[1]`, `null`, `[1,2.5]`} {
		var r Range
		if json.Unmarshal([]byte(s), &r) == nil {
			t.Fatal(s)
		}
	}
	for _, n := range []int{0, 17} {
		_, err := Execute(Request{Files: make([]FileSpec, n)}, func(string) ([]byte, error) { return nil, nil }, 0)
		if !errors.Is(err, ErrRequest) {
			t.Fatal(err)
		}
	}
}

func TestReadRegular(t *testing.T) {
	d := t.TempDir()
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Mkdir(filepath.Join(d, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"sub/x": "hello", ".env": "secret", "bad": "\xff", "nul": "a\x00", "large": strings.Repeat("a", MaxFileBytes+1), "max": strings.Repeat("a", MaxFileBytes)} {
		if err := os.WriteFile(filepath.Join(d, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	req := Request{}
	for _, name := range []string{"sub/x", "bad", "nul", "large", ".env", "../x", "btlog://id", ".npmrc", "sub", ".git/config", "max"} {
		req.Files = append(req.Files, FileSpec{Path: name})
	}
	resp, err := Execute(req, func(name string) ([]byte, error) { return ReadRegular(root, name) }, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, code := range []string{"", "not_text", "not_text", "too_large", "denied", "denied", "denied", "denied", "read_failed", "denied", ""} {
		if resp.Items[i].ErrorCode != code {
			t.Fatalf("%d: %+v", i, resp.Items[i])
		}
	}
	if resp.Items[0].Ranges[0].Text != "hello" || !resp.Items[10].Truncated || len(resp.Items[10].Ranges) != 0 {
		t.Fatal("regular/long line")
	}
	for _, name := range []string{"sub", "sub/x"} {
		link := "link" + filepath.Base(name)
		if err := os.Symlink(name, filepath.Join(d, link)); err != nil {
			t.Skip(err)
		}
		if name == "sub" {
			link += "/x"
		}
		if _, err := ReadRegular(root, link); err == nil {
			t.Fatal(link)
		}
	}
}

func TestBudget(t *testing.T) {
	req := Request{Files: []FileSpec{{Path: "a"}, {Path: "b"}, {Path: "a", Ranges: []Range{{1, 1}, {5, 50}}}}}
	line := "你好<\"&\t\n"
	read := func(name string) ([]byte, error) {
		if name == "b" {
			return nil, os.ErrNotExist
		}
		return []byte(strings.Repeat(line, 300)), nil
	}
	for _, budget := range []int{1, 700, 1200, 2000, DefaultBudget} {
		resp, err := Execute(req, read, budget)
		if budget == 1 {
			if err != ErrBudget {
				t.Fatal(err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(resp)
		if !resp.Truncated || resp.Bytes != len(data) || resp.Bytes > budget || resp.Items[1].ErrorCode != "not_found" || resp.Items[2].Version == "" {
			t.Fatal(resp.Bytes, budget)
		}
		first := resp.Items[0]
		if first.NextRange == nil {
			t.Fatal(first)
		}
		n := first.NextRange[0] - 1
		if n > 0 && first.Ranges[0].Text != strings.Repeat(line, n) {
			t.Fatal(n)
		}
		if budget == DefaultBudget && n != DefaultLines {
			t.Fatal(n)
		}
	}
}
