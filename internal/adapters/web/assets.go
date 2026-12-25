package web

import "embed"

// embedded is the built page. With "all:" files that begin with _ are included,
// too; without it they are left out silently.
//
//go:embed all:dist
var embedded embed.FS
