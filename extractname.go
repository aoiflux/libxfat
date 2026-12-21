package libxfat

import (
	"fmt"
	"path/filepath"
	"strings"
)

// exfatForbiddenNameChars are the characters Table 35 of the exFAT specification
// forbids in a FileName, apart from the control range U+0000-U+001F, which
// checkExtractName tests separately. A conformant volume cannot contain them, so
// a name that does was crafted or damaged, and on a host each one is a hazard:
// "/" and "\" split the name into path components, and ":" opens an NTFS
// alternate data stream instead of creating a file.
const exfatForbiddenNameChars = `"*/:<>?\|`

// lastControlRune is the end of the control range exFAT forbids in a name.
const lastControlRune = 0x1F

// windowsDeviceNames are the names Win32 maps to a device rather than a file,
// whatever extension follows them: writing "NUL.txt" writes to the null device.
// The list is Microsoft's ("Naming Files, Paths, and Namespaces"), including the
// superscript-digit ports, plus the console names Go's own filepath package also
// treats as reserved.
var windowsDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM0": {}, "COM1": {}, "COM2": {}, "COM3": {}, "COM4": {},
	"COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"COM¹": {}, "COM²": {}, "COM³": {},
	"LPT0": {}, "LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {},
	"LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
	"LPT¹": {}, "LPT²": {}, "LPT³": {},
	"CONIN$": {}, "CONOUT$": {},
}

// checkExtractName reports whether name can be created on the host as one path
// component that the host will store under exactly that name. It returns nil, or
// an error wrapping ErrNameRefused that says which rule the name broke.
//
// The rules that come from exFAT apply on every host, so that an image extracts
// to the same set of files wherever it is extracted. windowsRules adds the ones
// that come from Win32, whose name handling strips a trailing dot or space and
// turns device names into devices; ExtractAllFilesWithOptions sets it on Windows,
// and anywhere else when ExtractOptions.PortableNames asks for it.
//
// A refusal is the only safe answer. Renaming the entry would write the content
// under a name the volume never recorded, and the name is evidence.
func checkExtractName(name string, windowsRules bool) error {
	refuse := func(rule string, args ...any) error {
		return fmt.Errorf("%w: %q %s", ErrNameRefused, name, fmt.Sprintf(rule, args...))
	}

	switch name {
	case "":
		return refuse("is empty")
	case ".", "..":
		// Not forbidden by exFAT's character table, but on every host these name
		// the directory itself and its parent rather than a new entry.
		return refuse("names a directory or its parent on every host")
	}
	for _, r := range name {
		if r <= lastControlRune {
			return refuse("contains the control character U+%04X, which exFAT does not allow in a name", r)
		}
		if strings.ContainsRune(exfatForbiddenNameChars, r) {
			return refuse("contains %q, which exFAT does not allow in a name", r)
		}
	}

	if windowsRules {
		// Win32 drops a trailing dot or space when it opens a name, so "file." would
		// be stored as "file" - colliding with a sibling of that name, and blamed on
		// the wrong entry when it does.
		if last := name[len(name)-1]; last == '.' || last == ' ' {
			return refuse("ends in a dot or a space, which Windows strips, storing it as another name")
		}
		if device := windowsDeviceBase(name); device != "" {
			return refuse("is the Windows device name %s", device)
		}
	}

	// Defence in depth: whatever the rules above miss, a name the host's own path
	// package does not consider a single local component is not written.
	if !filepath.IsLocal(name) {
		return refuse("is not a local file name on this host")
	}
	return nil
}

// windowsDeviceBase returns the device name that name opens on Windows, or "" if
// it opens a file. Win32 matches a device on the part before the first dot, with
// trailing spaces ignored and in any case, so "nul .txt" is the null device too.
func windowsDeviceBase(name string) string {
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	if _, ok := windowsDeviceNames[base]; ok {
		return base
	}
	return ""
}
