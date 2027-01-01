package vault

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// The fixes the curator offers for what it finds. Each is one small edit of
// one note, asked for by the owner or an agent; nothing here runs on its
// own.

// RelatedHeading is the section AddRelatedLink keeps its links in.
const RelatedHeading = "Related"

// editContent runs a guarded read, transform and write of one note. transform
// gets the whole content and returns the new one; an unchanged result writes
// nothing. It returns the note's hash after the edit.
func (v *Vault) editContent(notePath, expectedHash string, transform func(content, body string) (string, error)) (changed bool, hash string, err error) {
	abs, err := v.resolveNote(notePath)
	if err != nil {
		return false, "", err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	note, err := v.readAbs(abs)
	if err != nil {
		return false, "", err
	}
	if expectedHash != "" && note.Hash != expectedHash {
		return false, "", fmt.Errorf("%w: %s", ErrConflict, notePath)
	}
	data, err := transform(note.Content, note.Body)
	if err != nil {
		return false, "", err
	}
	if data == note.Content {
		return false, note.Hash, nil
	}
	if int64(len(data)) > v.maxSize {
		return false, "", fmt.Errorf("%w: %s (%d bytes)", ErrTooLarge, notePath, len(data))
	}
	if err := v.writeAtomic(abs, []byte(data)); err != nil {
		return false, "", err
	}
	return true, hashOf([]byte(data)), nil
}

// RewriteLink changes every link of a note that points at link (as written)
// to point at to, keeping the link's text. With an empty to the link is
// taken out and its text stays: [[x|the plan]] becomes "the plan", [[x]]
// becomes "x", [text](x.md) becomes "text". It returns how many links
// changed.
func (v *Vault) RewriteLink(notePath, link, to, expectedHash string) (n int, hash string, err error) {
	link = strings.TrimSpace(link)
	if link == "" {
		return 0, "", fmt.Errorf("%w: empty link", ErrInvalidPath)
	}
	q := regexp.QuoteMeta(link)
	wiki := regexp.MustCompile(`\[\[` + q + `(#[^\]|]*)?(\|[^\]]*)?\]\]`)
	md := regexp.MustCompile(`\[([^\]]*)\]\(` + q + `(#[^)\s]*)?\)`)
	_, hash, err = v.editContent(notePath, expectedHash, func(content, body string) (string, error) {
		head := content[:len(content)-len(body)]
		body = wiki.ReplaceAllStringFunc(body, func(m string) string {
			n++
			sub := wiki.FindStringSubmatch(m)
			if to == "" {
				if alias := strings.TrimPrefix(sub[2], "|"); alias != "" {
					return alias
				}
				return link
			}
			return "[[" + wikiTarget(to) + sub[1] + sub[2] + "]]"
		})
		body = md.ReplaceAllStringFunc(body, func(m string) string {
			n++
			sub := md.FindStringSubmatch(m)
			if to == "" {
				return sub[1]
			}
			return "[" + sub[1] + "](" + relLink(notePath, to) + sub[2] + ")"
		})
		return head + body, nil
	})
	return n, hash, err
}

// wikiTarget is how a note is named inside [[ ]]: its path without the
// extension, which resolves from anywhere in the vault.
func wikiTarget(notePath string) string { return strings.TrimSuffix(notePath, ".md") }

// relLink is the markdown link target from one note to another.
func relLink(from, to string) string {
	fromDir := strings.Split(path.Dir(from), "/")
	toParts := strings.Split(to, "/")
	if path.Dir(from) == "." {
		fromDir = nil
	}
	i := 0
	for i < len(fromDir) && i < len(toParts)-1 && fromDir[i] == toParts[i] {
		i++
	}
	return strings.Repeat("../", len(fromDir)-i) + strings.Join(toParts[i:], "/")
}

// AddRelatedLink adds a link to target to the note's Related section, which
// it starts when the note has none. A note that already links the target is
// left alone.
func (v *Vault) AddRelatedLink(notePath, target, targetTitle, expectedHash string) (added bool, hash string, err error) {
	if _, err := v.resolveNote(target); err != nil {
		return false, "", err
	}
	line := "- [[" + wikiTarget(target)
	if t := strings.NewReplacer("|", " ", "]", " ", "[", " ", "\n", " ").Replace(strings.TrimSpace(targetTitle)); t != "" {
		line += "|" + t
	}
	line += "]]"
	return v.editContent(notePath, expectedHash, func(content, body string) (string, error) {
		if strings.Contains(body, "[["+wikiTarget(target)+"]]") || strings.Contains(body, "[["+wikiTarget(target)+"|") {
			return content, nil
		}
		return content[:len(content)-len(body)] + appendToSection(body, RelatedHeading, line), nil
	})
}

// MergeTagsResult says what MergeTags did.
type MergeTagsResult struct {
	Changed []string `json:"changed"` // notes whose frontmatter was retagged
	// Inline are notes that still carry one of the old tags as a #hashtag
	// in their text, which is content and is not rewritten.
	Inline []string `json:"inline"`
}

// MergeTags retags every note that has one of the tags in from in its
// frontmatter with to instead. Hashtags written in the text stay as they
// are.
func (v *Vault) MergeTags(ix *Index, from []string, to string) (MergeTagsResult, error) {
	res := MergeTagsResult{Changed: []string{}, Inline: []string{}}
	to = strings.Join(normalizeTags([]string{to}), "")
	from = normalizeTags(from)
	if to == "" || len(from) == 0 {
		return res, fmt.Errorf("%w: merge needs tags to merge and a tag to keep", ErrInvalidPath)
	}
	paths := map[string]bool{}
	for _, t := range from {
		if t == to {
			continue
		}
		for _, p := range ix.PathsByTag(t) {
			paths[p] = true
		}
	}
	for _, p := range sortedKeys(paths) {
		note, err := v.Read(p)
		if err != nil {
			return res, err
		}
		had := false
		for _, t := range frontmatterTags(note.Frontmatter) {
			for _, f := range from {
				had = had || strings.EqualFold(t, f)
			}
		}
		if had {
			if _, err := v.RemoveTags(p, from, ""); err != nil {
				return res, err
			}
			if _, err := v.AddTags(p, []string{to}, ""); err != nil {
				return res, err
			}
			res.Changed = append(res.Changed, p)
		}
		if err := ix.Update(p); err != nil {
			return res, err
		}
		if e, ok := ix.Get(p); ok {
			for _, t := range e.Tags {
				for _, f := range from {
					if t == f && t != to {
						res.Inline = append(res.Inline, p)
					}
				}
			}
		}
	}
	res.Inline = dedupe(res.Inline)
	return res, nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
