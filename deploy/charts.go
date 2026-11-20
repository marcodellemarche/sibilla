package deploy

import _ "embed"

// ProjectChartArchive is the pinned project chart, so a project installs
// without the chart repository being reachable.
//
//go:embed charts/supabase-project.tgz
var ProjectChartArchive []byte
