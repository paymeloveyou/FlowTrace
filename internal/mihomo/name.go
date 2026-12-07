package mihomo

import "strings"

// localName turns a pipe's name into what the interface shows: the client
// that owns it when the name says so (Sparkle\mihomo is Sparkle), else the
// name itself.
func localName(pipe string) string {
	for _, part := range strings.FieldsFunc(pipe, func(r rune) bool { return r == '\\' || r == '/' }) {
		if !strings.EqualFold(part, "mihomo") {
			return part
		}
	}
	return pipe
}
