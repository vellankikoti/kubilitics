package graph

import (
	"github.com/kubilitics/kubilitics-backend/internal/models"
)

// BfsWalk exports the internal bfsWalk function for cross-namespace counting.
func BfsWalk(adj map[string]map[string]bool, startKey string) map[string]bool {
	return bfsWalk(adj, startKey)
}

// RefKey exports the internal refKey helper.
func RefKey(r models.ResourceRef) string {
	return refKey(r)
}
