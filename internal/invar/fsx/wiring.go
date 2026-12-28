package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// PatchOutcome describes the result of a controlled marker-anchored wiring patch.
type PatchOutcome string

const (
	PatchApplied       PatchOutcome = "PATCHED"
	PatchUnchanged     PatchOutcome = "UNCHANGED"
	PatchMissingFile   PatchOutcome = "MISSING_FILE"
	PatchMissingAnchor PatchOutcome = "MISSING_ANCHOR"
)

const (
	wiringBeginPrefix = "// +invar:wiring:begin "
	wiringEndPrefix   = "// +invar:wiring:end "
)

// PatchAnchor idempotently inserts snippet inside the marker-bounded block:
//
//	// +invar:wiring:begin <anchor>
//	...
//	// +invar:wiring:end <anchor>
//
// It fails closed when anchor markers are malformed or duplicated, returns
// PatchMissingFile / PatchMissingAnchor for graceful fallback in handwritten repos,
// and respects FileManager's OverlayFS when dryRun is enabled.
func (fm *FileManager) PatchAnchor(relPath, anchor, dedupKey, snippet string) (PatchOutcome, error) {
	anchor = strings.TrimSpace(anchor)
	if anchor == "" {
		return "", fmt.Errorf("patch %s: wiring anchor name is required", relPath)
	}

	raw, err := fm.fs.ReadFile(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return PatchMissingFile, nil
		}
		return "", fmt.Errorf("read wiring target %s: %w", relPath, err)
	}

	updated, outcome, err := applyAnchorPatch(relPath, string(raw), anchor, dedupKey, snippet)
	if err != nil {
		return "", err
	}
	switch outcome {
	case PatchMissingAnchor:
		return PatchMissingAnchor, nil
	case PatchUnchanged:
		fm.record(OpUnchanged, relPath)
		return PatchUnchanged, nil
	case PatchApplied:
		if err := fm.fs.WriteFile(relPath, []byte(updated), 0o644); err != nil {
			return "", fmt.Errorf("write patched wiring target %s: %w", relPath, err)
		}
		fm.record(OpUpdated, relPath)
		return PatchApplied, nil
	default:
		return outcome, nil
	}
}

func applyAnchorPatch(relPath, src, anchor, dedupKey, snippet string) (string, PatchOutcome, error) {
	hasCRLF := strings.Contains(src, "\r\n")
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	trailingNL := strings.HasSuffix(norm, "\n")
	body := strings.TrimSuffix(norm, "\n")

	var lines []string
	if body != "" {
		lines = strings.Split(body, "\n")
	}

	beginMarker := wiringBeginPrefix + anchor
	endMarker := wiringEndPrefix + anchor

	beginIdx := -1
	endIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == beginMarker {
			if beginIdx >= 0 {
				return "", "", fmt.Errorf("%s:%d: duplicate wiring anchor begin marker %q (first line %d): keep one begin/end pair", relPath, i+1, anchor, beginIdx+1)
			}
			beginIdx = i
		} else if trimmed == endMarker {
			if endIdx >= 0 {
				return "", "", fmt.Errorf("%s:%d: duplicate wiring anchor end marker %q (first line %d): keep one begin/end pair", relPath, i+1, anchor, endIdx+1)
			}
			endIdx = i
		}
	}

	if beginIdx < 0 && endIdx < 0 {
		return src, PatchMissingAnchor, nil
	}
	if beginIdx < 0 || endIdx < 0 || endIdx <= beginIdx {
		return "", "", fmt.Errorf("%s: malformed wiring anchor %q (begin line=%d, end line=%d): restore one ordered begin/end pair", relPath, anchor, beginIdx+1, endIdx+1)
	}

	cleanSnippet := strings.ReplaceAll(snippet, "\r\n", "\n")
	cleanSnippet = strings.TrimRight(cleanSnippet, "\n")
	if strings.TrimSpace(cleanSnippet) == "" {
		return src, PatchUnchanged, nil
	}

	key := strings.TrimSpace(dedupKey)
	if key == "" {
		for _, sl := range strings.Split(cleanSnippet, "\n") {
			if t := strings.TrimSpace(sl); t != "" {
				key = t
				break
			}
		}
	}

	blockContent := strings.Join(lines[beginIdx+1:endIdx], "\n")
	if key != "" && strings.Contains(blockContent, key) {
		return src, PatchUnchanged, nil
	}

	snippetLines := strings.Split(cleanSnippet, "\n")
	nextLines := make([]string, 0, len(lines)+len(snippetLines))
	nextLines = append(nextLines, lines[:endIdx]...)
	nextLines = append(nextLines, snippetLines...)
	nextLines = append(nextLines, lines[endIdx:]...)

	out := strings.Join(nextLines, "\n")
	if trailingNL {
		out += "\n"
	}
	if hasCRLF {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return out, PatchApplied, nil
}
