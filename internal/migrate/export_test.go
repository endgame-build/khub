package migrate

import (
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// Doc and Rewrite expose the per-document rewrite to the fuzz target in
// package migrate_test.
func Doc(rtype *schema.ResolvedType, text, format string, scan *omap.Map) (Rewrite, error) {
	return rewriteDoc(planEntity, rtype, "", text, format, scan)
}

type Rewrite = rewrite
