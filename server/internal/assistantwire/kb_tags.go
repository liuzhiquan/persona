package assistantwire

// KBTagsRoute is GET /api/v1/kb/tags.
const KBTagsRoute = "GET /api/v1/kb/tags"

func init() { Routes = append(Routes, KBTagsRoute) }

// KBTagCount is one tag and how many entries carry it across the requested kinds.
type KBTagCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// KBTagsResponse is GET /api/v1/kb/tags' body.
type KBTagsResponse struct {
	Tags []KBTagCount `json:"tags"`
}
