package renew

import (
	"bytes"

	"github.com/Deep-In-Sight/ai-usage-client/agent/internal/sharedread"
)

// Native says whether path (after following links) is a native
// executable by its first bytes: ELF, Mach-O (64-bit either byte order, or
// universal) or Windows PE ("MZ"). A script (npm's node launcher, a .cmd),
// an empty or short file, a folder or a missing file is not.
func Native(path string) bool {
	head, _, err := sharedread.ReadFile(path, 4) // read-only, bounded in time
	if err != nil {
		return false
	}
	if len(head) >= 2 && bytes.Equal(head[:2], []byte("MZ")) {
		return true
	}
	if len(head) < 4 {
		return false
	}
	for _, magic := range [][]byte{
		{0x7f, 'E', 'L', 'F'},
		{0xfe, 0xed, 0xfa, 0xcf},
		{0xcf, 0xfa, 0xed, 0xfe},
		{0xca, 0xfe, 0xba, 0xbe},
	} {
		if bytes.Equal(head, magic) {
			return true
		}
	}
	return false
}
