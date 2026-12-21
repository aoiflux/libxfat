package libxfat

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

// TestCheckExtractNameRules pins every rule the extraction name check applies,
// with and without the Windows rules, on whatever host runs it. The check is pure,
// so a Linux run proves the Windows rules and a Windows run proves the rest.
func TestCheckExtractNameRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		// everywhere is refused whatever the host; windows only under the Windows
		// rules. A name with neither set is accepted both ways.
		everywhere, windows bool
	}{
		// exFAT's own rules, which hold on every host.
		{name: "", everywhere: true},
		{name: ".", everywhere: true},
		{name: "..", everywhere: true},
		{name: "a:b", everywhere: true}, // an NTFS alternate data stream
		{name: `a\b`, everywhere: true}, // a path separator on Windows
		{name: "a/b", everywhere: true}, // a path separator everywhere
		{name: "x\x01y", everywhere: true},
		{name: "\x00", everywhere: true},
		{name: "tab\there", everywhere: true},
		{name: `quote"`, everywhere: true},
		{name: "star*", everywhere: true},
		{name: "less<", everywhere: true},
		{name: "more>", everywhere: true},
		{name: "what?", everywhere: true},
		{name: "pipe|", everywhere: true},

		// Win32's rules.
		{name: "NUL", windows: true},
		{name: "nul", windows: true},
		{name: "NUL.txt", windows: true},
		{name: "nul .txt", windows: true},
		{name: "NUL.tar.gz", windows: true},
		{name: "COM1", windows: true},
		{name: "com0", windows: true},
		{name: "COM¹", windows: true},
		{name: "LPT³.log", windows: true},
		{name: "LPT9.log", windows: true},
		{name: "CONIN$", windows: true},
		{name: "conout$", windows: true},
		{name: "AUX", windows: true},
		{name: "PRN.", windows: true},
		{name: "space ", windows: true},
		{name: "dot.", windows: true},
		{name: "...", windows: true},

		// Accepted both ways: none of these is a device, a separator or stripped.
		{name: "$MBR"},
		{name: "$Unnamed-17"},
		{name: "café"},
		{name: " leading"},
		{name: ".hidden"},
		{name: "CONSOLE"},
		{name: "NULL.txt"},
		{name: "COM10"},
		{name: "LPT"},
		{name: "nul_file"},
		{name: "a.b.c"},
		{name: "\U0001F600"},
		{name: strings.Repeat("x", 255)},
	} {
		for _, windowsRules := range []bool{false, true} {
			// On Windows the final filepath.IsLocal check already refuses device
			// names, so with the rules off the host decides. Extraction never runs
			// that combination: on Windows the rules are always on.
			if tc.windows && !windowsRules && runtime.GOOS == "windows" {
				continue
			}
			err := checkExtractName(tc.name, windowsRules)
			wantRefused := tc.everywhere || (tc.windows && windowsRules)
			switch {
			case wantRefused && !errors.Is(err, ErrNameRefused):
				t.Errorf("checkExtractName(%q, windows=%v) = %v, want ErrNameRefused", tc.name, windowsRules, err)
			case !wantRefused && err != nil:
				t.Errorf("checkExtractName(%q, windows=%v) = %v, want nil", tc.name, windowsRules, err)
			}
		}
	}
}

// TestCheckExtractNameSaysWhy checks that a refusal carries the name and the rule,
// since the record it ends up in is what an examiner reads.
func TestCheckExtractNameSaysWhy(t *testing.T) {
	for name, want := range map[string]string{
		"a:b":     `contains ':'`,
		"x\x01y":  "U+0001",
		"..":      "parent",
		"NUL.txt": "device name NUL",
		"dot.":    "dot or a space",
	} {
		err := checkExtractName(name, true)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("checkExtractName(%q) = %v, want a message containing %q", name, err, want)
		}
	}
}

// FuzzExtractName holds the property the check exists for: a name it accepts is
// one path component that stays where it is put. Anything else would let a crafted
// volume name write somewhere other than beneath the destination.
func FuzzExtractName(f *testing.F) {
	for _, seed := range []string{
		"readme.txt", "..", ".", "a/b", `a\b`, "a:b", "NUL", "nul .txt", "dot.",
		"COM¹", "x\x01y", "", "café", string(utf16.Decode([]uint16{0xD800})),
	} {
		f.Add(seed, false)
		f.Add(seed, true)
	}
	f.Fuzz(func(t *testing.T, name string, windowsRules bool) {
		if checkExtractName(name, windowsRules) != nil {
			return
		}
		if name == "" || name == "." || name == ".." {
			t.Fatalf("accepted %q, which names no new entry", name)
		}
		if strings.ContainsAny(name, `/\`) {
			t.Fatalf("accepted %q, which contains a separator", name)
		}
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			t.Fatalf("accepted %q, which is not one local path component here", name)
		}
		if windowsRules {
			if last := name[len(name)-1]; last == '.' || last == ' ' {
				t.Fatalf("accepted %q under the Windows rules despite its trailing %q", name, last)
			}
		}
	})
}
