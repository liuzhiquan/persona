package todolist

const (
	// repliesMost and repliesBytes bound the answers kept: full notes/review lists can exceed 16 MiB; the byte budget
	// still bounds memory.
	repliesMost  = 8
	repliesBytes = MaxResponseBytes
)

// Replies is the last answers of a list, by query K: at most repliesMost of them and repliesBytes in all, the oldest
// going first. Its holder locks around it (the assistant's todoListResponseCache, which also builds each query once).
// The zero value is ready. (Moved from the assistant's todo_list_cache.go, #38442.)
type Replies[K comparable] struct {
	entries map[K]*Reply
	order   []K
	size    int
	stats   CacheStats
}

// Entry is the answer kept for key; nil for none.
func (cache *Replies[K]) Entry(key K) *Reply { return cache.entries[key] }

// Stats are the cache's counters (Serve records into them).
func (cache *Replies[K]) Stats() *CacheStats { return &cache.stats }

// Replace keeps reply as key's answer (nil: keeps none), letting the oldest answers go to stay within the bounds.
func (cache *Replies[K]) Replace(key K, reply *Reply) {
	if previous := cache.entries[key]; previous != nil {
		for index, item := range cache.order {
			if item == key {
				copy(cache.order[index:], cache.order[index+1:])
				cache.order = cache.order[:len(cache.order)-1]
				break
			}
		}
		cache.size -= previous.Size()
		delete(cache.entries, key)
	}
	if reply == nil {
		return
	}
	for len(cache.order) >= repliesMost || cache.size+reply.Size() > repliesBytes {
		oldest := cache.order[0]
		cache.order = cache.order[1:]
		cache.size -= cache.entries[oldest].Size()
		delete(cache.entries, oldest)
		cache.stats.Evict()
	}
	if cache.entries == nil {
		cache.entries = make(map[K]*Reply)
	}
	cache.entries[key] = reply
	cache.order = append(cache.order, key)
	cache.size += reply.Size()
}
