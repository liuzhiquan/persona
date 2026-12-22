package todolist

import "testing"

// The kept answers: a new one for a query replaces its last, the oldest goes first past repliesMost or repliesBytes,
// and keeping none forgets the query's (#38442).
func TestRepliesKeepTheNewestWithinTheirBounds(t *testing.T) {
	var cache Replies[string]
	first := &Reply{body: []byte("first")}
	cache.Replace("q", first)
	if cache.Entry("q") != first || cache.Entry("other") != nil {
		t.Fatalf("kept %v, other %v", cache.Entry("q"), cache.Entry("other"))
	}
	second := &Reply{body: []byte("second answer")}
	cache.Replace("q", second)
	if cache.Entry("q") != second || len(cache.order) != 1 || cache.size != len("second answer") {
		t.Fatalf("a query's new answer replaces its last: order %v, size %d", cache.order, cache.size)
	}
	for i := range repliesMost {
		key := string(rune('a' + i))
		cache.Replace(key, &Reply{body: []byte(key)})
	}
	if cache.Entry("q") != nil || cache.Entry("a") == nil || len(cache.order) != repliesMost {
		t.Errorf("the oldest answer should go first: q kept %v, a kept %v, %d kept", cache.Entry("q") != nil,
			cache.Entry("a") != nil, len(cache.order))
	}
	cache.Replace("a", &Reply{body: make([]byte, repliesBytes)})
	if len(cache.order) != 1 || cache.Entry("a") == nil || cache.size != repliesBytes {
		t.Errorf("an answer of the whole byte budget leaves only itself: order %v, size %d", cache.order, cache.size)
	}
	cache.Replace("a", nil)
	if cache.Entry("a") != nil || len(cache.order) != 0 || cache.size != 0 {
		t.Errorf("keeping none forgets the query: order %v, size %d", cache.order, cache.size)
	}
}
