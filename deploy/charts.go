package deploy

import _ "embed"

// ProjectChartArchive is the pinned project chart, so a project installs
// without the chart repository being reachable.
//
//go:embed charts/supabase-project.tgz
var ProjectChartArchive []byte

// OperatorChartArchive is the pinned operator chart, so installing the
// operator on a server needs no chart repository either.
//
//go:embed charts/supabase-operator.tgz
var OperatorChartArchive []byte
