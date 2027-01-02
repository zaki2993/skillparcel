package parcel

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestDecodeShared(t *testing.T) {
	sha, hash := strings.Repeat("a", 40), strings.Repeat("b", 64)
	good := Shared{1, "web", []Entry{{"tdd", "https://github.com/o/r/tree/" + sha + "/skills/tdd", hash}}}
	data, err := good.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := got.Encode()
	if !bytes.Equal(data, again) {
		t.Errorf("bytes changed:\n%s\n%s", data, again)
	}

	swap := func(old, new string) []byte { return []byte(strings.Replace(string(data), old, new, 1)) }
	for name, bad := range map[string][]byte{
		"json":            []byte("{"),
		"no version":      []byte(`{"name":"web"}`),
		"unknown field":   swap(`"name"`, `"user": "x", "name"`),
		"second value":    append(bytes.Clone(data), '{', '}'),
		"too large":       append(bytes.Clone(data), bytes.Repeat([]byte(" "), maxShareSize)...),
		"host":            swap("github.com", "example.com"),
		"short commit":    swap(sha, sha[:7]),
		"branch":          swap(sha, "main"),
		"dot dot":         swap("skills/tdd", "skills/%2e%2e"),
		"bad skill name":  swap(`"name": "tdd"`, `"name": "../x"`),
		"control in name": swap(`"web"`, `"a\u001b[2Jb"`),
		"hidden in name":  swap(`"web"`, `"a\u202eb"`),
		"bad hash":        swap(hash, "123"),
		"no skills":       []byte(`{"skillparcel":1,"name":"web","skills":[]}`),
	} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := Decode([]byte(`{"skillparcel":2,"new":true}`)); !errors.Is(err, ErrNewer) {
		t.Errorf("newer version: %v", err)
	}
}

func TestFileName(t *testing.T) {
	for name, want := range map[string]string{
		"web": "web.parcel.json", "My Web 2!": "my-web-2.parcel.json",
		"../x": "x.parcel.json", "é": "skills.parcel.json",
	} {
		if got := FileName(name); got != want {
			t.Errorf("FileName(%q) = %q, want %q", name, got, want)
		}
	}
}
