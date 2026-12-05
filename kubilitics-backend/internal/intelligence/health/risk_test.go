package health

import (
	"fmt"
	"testing"
)

func TestRiskLevel(t *testing.T) {
	tests := []struct {
		score float64
		want  string
	}{
		{100, "critical"},
		{76, "critical"},
		{75, "high"},
		{55, "high"},
		{54, "medium"},
		{30, "medium"},
		{29, "low"},
		{0, "low"},
	}
	for _, tt := range tests {
		got := riskLevel(tt.score)
		if got != tt.want {
			t.Errorf("riskLevel(%v) = %q, want %q", tt.score, got, tt.want)
		}
	}
}

func TestRiskRankingSortsDescending(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"good", "medium", "bad"},
		workloads: map[string][]WorkloadInfo{
			"good": {
				{Key: "Deployment/good/api", Kind: "Deployment", Namespace: "good", Replicas: 3, HasPDB: true, HasHPA: true, IsScalable: true},
			},
			"medium": {
				{Key: "Deployment/medium/api", Kind: "Deployment", Namespace: "medium", Replicas: 2, HasPDB: true, HasHPA: false, IsScalable: true},
			},
			"bad": {
				{Key: "Deployment/bad/app1", Kind: "Deployment", Namespace: "bad", Replicas: 1, HasPDB: false, HasHPA: false, IsScalable: true, IsSPOF: true},
			},
		},
		// Score set explicitly per namespace (bad > medium > good): the new
		// max-RPN formula (maxWorkloadCriticality) needs a real Score to
		// rank on, unlike the old 100-healthScore formula which didn't
		// read CriticalityInfo at all. Fixture-completeness gap, not a
		// production bug — same pattern as Feature 3's NodeMaxReplicas fix.
		criticality: map[string]CriticalityInfo{
			"Deployment/good/api":   {FanIn: 0, Score: 5.0},
			"Deployment/medium/api": {FanIn: 1, Score: 45.0},
			"Deployment/bad/app1":   {FanIn: 3, Score: 95.0},
		},
		edges: nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if ranking.ClusterID != "test-cluster" {
		t.Errorf("expected cluster ID %q, got %q", "test-cluster", ranking.ClusterID)
	}
	if len(ranking.Namespaces) != 3 {
		t.Fatalf("expected 3 namespaces, got %d", len(ranking.Namespaces))
	}

	// Verify descending order
	for i := 1; i < len(ranking.Namespaces); i++ {
		if ranking.Namespaces[i].RiskScore > ranking.Namespaces[i-1].RiskScore {
			t.Errorf("risk ranking not sorted descending: %v > %v at positions %d, %d",
				ranking.Namespaces[i].RiskScore, ranking.Namespaces[i-1].RiskScore, i, i-1)
		}
	}

	// "bad" should be highest risk
	if ranking.Namespaces[0].Namespace != "bad" {
		t.Errorf("expected highest risk namespace to be 'bad', got %q", ranking.Namespaces[0].Namespace)
	}

	// "good" should be lowest risk
	last := ranking.Namespaces[len(ranking.Namespaces)-1]
	if last.Namespace != "good" {
		t.Errorf("expected lowest risk namespace to be 'good', got %q", last.Namespace)
	}
}

// TestRiskScoreIsMaxWorkloadCriticality replaces the old
// TestRiskScoreIsInverseOfHealth: namespace risk is now the max RPN
// criticality score among its workloads, not 100-healthScore. This is an
// intentional behavior change mirroring Feature 2's own node-level fix
// (worst case dominates, not an averaged/inverted blend), not a
// regression — a namespace with one catastrophic resource and many
// healthy ones must not have its risk score diluted.
func TestRiskScoreIsMaxWorkloadCriticality(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {
				{Key: "Deployment/ns1/healthy", Kind: "Deployment", Namespace: "ns1", Replicas: 3, HasPDB: true, HasHPA: true, IsScalable: true},
				{Key: "Deployment/ns1/bad", Kind: "Deployment", Namespace: "ns1", Replicas: 1, IsScalable: true, IsSPOF: true},
			},
		},
		criticality: map[string]CriticalityInfo{
			"Deployment/ns1/healthy": {Score: 8.0},
			"Deployment/ns1/bad":     {Score: 92.0, IsSPOF: true},
		},
		edges: nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if ranking.Namespaces[0].RiskScore != 92.0 {
		t.Errorf("risk score should be the max workload criticality (92.0), got %v — a catastrophic resource must not be diluted by a healthy sibling", ranking.Namespaces[0].RiskScore)
	}
}

func TestRiskRankingSPOFCount(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {
				{Key: "Deployment/ns1/app1", Kind: "Deployment", Namespace: "ns1", Replicas: 1, IsSPOF: true, IsScalable: true},
				{Key: "Deployment/ns1/app2", Kind: "Deployment", Namespace: "ns1", Replicas: 1, IsSPOF: true, IsScalable: true},
				{Key: "Deployment/ns1/app3", Kind: "Deployment", Namespace: "ns1", Replicas: 3, IsSPOF: false, IsScalable: true},
			},
		},
		criticality: map[string]CriticalityInfo{},
		edges:       nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if ranking.Namespaces[0].SPOFCount != 2 {
		t.Errorf("expected 2 SPOFs, got %d", ranking.Namespaces[0].SPOFCount)
	}
}

func TestRiskRankingCrossNSDependencies(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {
				{Key: "Deployment/ns1/app1", Kind: "Deployment", Namespace: "ns1", Replicas: 2, IsScalable: true},
			},
		},
		criticality: map[string]CriticalityInfo{},
		edges: []EdgeInfo{
			{SourceKey: "Deployment/ns1/app1", TargetKey: "Service/ns2/svc1", SourceNamespace: "ns1", TargetNamespace: "ns2"},
			{SourceKey: "Deployment/ns1/app1", TargetKey: "Service/ns3/svc1", SourceNamespace: "ns1", TargetNamespace: "ns3"},
			{SourceKey: "Deployment/ns1/app1", TargetKey: "Service/ns1/svc1", SourceNamespace: "ns1", TargetNamespace: "ns1"},
		},
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if ranking.Namespaces[0].CrossNSDependencies != 2 {
		t.Errorf("expected 2 cross-ns deps, got %d", ranking.Namespaces[0].CrossNSDependencies)
	}
}

func TestRiskRankingEmptyNamespace(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"empty"},
		workloads: map[string][]WorkloadInfo{
			"empty": {},
		},
		criticality: map[string]CriticalityInfo{},
		edges:       nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if len(ranking.Namespaces) != 1 {
		t.Fatalf("expected 1 namespace, got %d", len(ranking.Namespaces))
	}

	ns := ranking.Namespaces[0]
	if ns.RiskScore != 0.0 {
		t.Errorf("expected risk score 0 for empty namespace, got %v", ns.RiskScore)
	}
	if ns.Level != "low" {
		t.Errorf("expected level %q, got %q", "low", ns.Level)
	}
	if ns.SPOFCount != 0 {
		t.Errorf("expected 0 SPOFs, got %d", ns.SPOFCount)
	}
}

func TestTopRisksGeneration(t *testing.T) {
	// Worst components should generate human-readable risks
	components := []ComponentScore{
		{Name: "spof_density", Score: 0.0, Weight: 0.25},
		{Name: "pdb_coverage", Score: 0.0, Weight: 0.20},
		{Name: "hpa_coverage", Score: 1.0, Weight: 0.15},
	}

	risks := buildTopRisks(components)
	if len(risks) == 0 {
		t.Error("expected at least one risk description")
	}
	if len(risks) > 3 {
		t.Errorf("expected at most 3 risk descriptions, got %d", len(risks))
	}
}

func TestTopRisksAllGood(t *testing.T) {
	// All good components -> no risks
	components := []ComponentScore{
		{Name: "spof_density", Score: 1.0, Weight: 0.25},
		{Name: "pdb_coverage", Score: 0.9, Weight: 0.20},
		{Name: "hpa_coverage", Score: 0.85, Weight: 0.15},
	}

	risks := buildTopRisks(components)
	if len(risks) != 0 {
		t.Errorf("expected no risks for good components, got %v", risks)
	}
}

func TestRiskRankingTopFindingsSortedByScoreAndIncludesSPOFReason(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {
				{Key: "Deployment/ns1/low", Kind: "Deployment", Namespace: "ns1", Name: "low", Replicas: 3, HasPDB: true, HasHPA: true, IsScalable: true},
				{Key: "Deployment/ns1/high", Kind: "Deployment", Namespace: "ns1", Name: "high", Replicas: 1, IsScalable: true, IsSPOF: true},
			},
		},
		criticality: map[string]CriticalityInfo{
			"Deployment/ns1/low":  {Score: 10.0, HasPDB: true, HasHPA: true, IsScalable: true},
			"Deployment/ns1/high": {Score: 90.0, IsSPOF: true, IsScalable: true},
		},
		edges: nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if len(ranking.TopFindings) != 2 {
		t.Fatalf("expected 2 findings, got %d", len(ranking.TopFindings))
	}
	if ranking.TopFindings[0].ResourceKey != "Deployment/ns1/high" {
		t.Errorf("expected highest-scoring finding first, got %q", ranking.TopFindings[0].ResourceKey)
	}
	if !ranking.TopFindings[0].IsSPOF {
		t.Error("expected top finding to be flagged IsSPOF")
	}
	found := false
	for _, r := range ranking.TopFindings[0].Reasons {
		if r == "Single point of failure — no redundancy if this resource fails" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a SPOF reason in top finding, got %v", ranking.TopFindings[0].Reasons)
	}
}

func TestRiskRankingTopFindingsLimitedTo10(t *testing.T) {
	workloads := make([]WorkloadInfo, 0, 15)
	criticality := make(map[string]CriticalityInfo, 15)
	for i := 0; i < 15; i++ {
		key := fmt.Sprintf("Deployment/ns1/app%d", i)
		workloads = append(workloads, WorkloadInfo{Key: key, Kind: "Deployment", Namespace: "ns1", Replicas: 1, IsScalable: true, IsSPOF: true})
		criticality[key] = CriticalityInfo{Score: float64(i + 1), IsSPOF: true, IsScalable: true}
	}
	data := &mockClusterData{
		namespaces:  []string{"ns1"},
		workloads:   map[string][]WorkloadInfo{"ns1": workloads},
		criticality: criticality,
		edges:       nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if len(ranking.TopFindings) != topFindingsLimit {
		t.Errorf("expected findings capped at %d, got %d", topFindingsLimit, len(ranking.TopFindings))
	}
	if ranking.TopFindings[0].Score != 15.0 {
		t.Errorf("expected the highest score (15.0) to survive the cap, got %v", ranking.TopFindings[0].Score)
	}
}

func TestRiskRankingTopFindingsEmptyWhenNoRisks(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {
				{Key: "Deployment/ns1/healthy", Kind: "Deployment", Namespace: "ns1", Replicas: 3, HasPDB: true, HasHPA: true, IsScalable: true},
			},
		},
		criticality: map[string]CriticalityInfo{
			"Deployment/ns1/healthy": {Score: 0, HasPDB: true, HasHPA: true, IsScalable: true},
		},
		edges: nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if len(ranking.TopFindings) != 0 {
		t.Errorf("expected no findings for a fully healthy workload, got %+v", ranking.TopFindings)
	}
}

func TestRiskRankingGeneratedAtSet(t *testing.T) {
	data := &mockClusterData{
		namespaces: []string{"ns1"},
		workloads: map[string][]WorkloadInfo{
			"ns1": {},
		},
		criticality: map[string]CriticalityInfo{},
		edges:       nil,
	}

	report := ComputeHealthReport("test-cluster", data)
	ranking := ComputeRiskRanking("test-cluster", data, report)

	if ranking.GeneratedAt.IsZero() {
		t.Error("expected GeneratedAt to be set")
	}
}
