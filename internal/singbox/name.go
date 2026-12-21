package singbox

import (
	"strings"

	"flowtrace/internal/clashjson"
)

func isSlash(r rune) bool { return r == '\\' || r == '/' }

// localName turns a pipe's name into what the interface shows: the client
// that owns it when the name says so (Hiddify\sing-box is Hiddify), else
// the name itself.
func localName(pipe string) string {
	for _, part := range strings.FieldsFunc(pipe, isSlash) {
		if !strings.EqualFold(part, "sing-box") && !strings.EqualFold(part, "singbox") {
			return part
		}
	}
	return pipe
}

// processName is the name of the process that opened a connection.
// sing-box writes its path alone (metadata.processPath), in the way of the
// system it runs on, which may not be this one: a router's
// /usr/bin/curl, this computer's C:\...\curl.exe. Snapshot reads it so,
// with clashjson.SingBoxProcess.
func processName(process, processPath string) string {
	return string(clashjson.SingBoxProcess([]byte(process), []byte(processPath)))
}

// normalizeRule is the rule that matched, without what it did: sing-box
// writes "domain=example.com => route(PROXY)", and the outbound is the
// connection's node and group already. A payload apart, as mihomo writes
// it, follows in brackets. Snapshot reads it so, with
// clashjson.AppendSingBoxRule.
func normalizeRule(rule, payload string) string {
	return string(clashjson.AppendSingBoxRule(nil, []byte(rule), []byte(payload)))
}
