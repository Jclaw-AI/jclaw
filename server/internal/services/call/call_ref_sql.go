package call

import "github.com/Jclaw-AI/jclaw/server/internal/platform/sqlref"

var (
	callRefWhere   = sqlref.IDOrLegacy("id", "legacy_call_id", "$1")
	callRefWhereCS = sqlref.IDOrLegacy("cs.id", "cs.legacy_call_id", "$1")
)
