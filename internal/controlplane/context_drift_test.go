package controlplane

import "testing"

func TestBuildContextDriftDetectsOutdatedPinnedVersions(t *testing.T) {
	result := buildContextDrift("task_1", true, []driftEntry{
		{
			ContextID:       "ctx_api",
			ContextName:     "Orders API",
			PinnedVersionID: "cv_1",
			PinnedRevision:  "1.0",
			LatestVersionID: "cv_2",
			LatestRevision:  "2.0",
		},
		{
			ContextID:       "ctx_std",
			ContextName:     "Go Standard",
			PinnedVersionID: "cv_std_1",
			PinnedRevision:  "1.0",
			LatestVersionID: "cv_std_1",
			LatestRevision:  "1.0",
		},
		{
			ContextID:       "ctx_draft",
			ContextName:     "Draft Spec",
			PinnedVersionID: "cv_d1",
			PinnedRevision:  "0.1",
			LatestVersionID: "",
			LatestRevision:  "",
		},
	})
	if result["task_id"] != "task_1" || result["has_active_run"] != true {
		t.Fatalf("unexpected header: %+v", result)
	}
	if result["drifted_count"] != 1 {
		t.Fatalf("expected drifted_count=1, got %v", result["drifted_count"])
	}
	items := result["items"].([]Object)
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	if items[0]["drifted"] != true || items[0]["latest_published_version_id"] != "cv_2" {
		t.Fatalf("first item should be drifted: %+v", items[0])
	}
	if items[1]["drifted"] != false {
		t.Fatalf("second item should not be drifted: %+v", items[1])
	}
	if items[2]["drifted"] != false || items[2]["latest_published_version_id"] != nil {
		t.Fatalf("unpublished context should not report drift and should serialize nil: %+v", items[2])
	}
}
