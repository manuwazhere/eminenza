package embedded

// refusedCount is how many refusals guardedStore keeps.
func (g *guardedStore) refusedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.refused)
}

// claimCount is how many places guardedStore has claimed.
func (g *guardedStore) claimCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.claims)
}
