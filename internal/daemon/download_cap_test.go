package daemon

import (
	"io"
	"net/http"
	"testing"
)

func TestSignedDownloadHiddenAfterSoftDeleteAndBackAfterRestore(t *testing.T) {
	a := newTestAPI(t)
	page := a.create("page", "Signed Download", "")
	downloadURL, _ := a.export(page.ID, "html")["downloadUrl"].(string)
	if downloadURL == "" {
		t.Fatal("export returned no downloadUrl")
	}
	status := func() int {
		t.Helper()
		resp, err := http.Get(downloadURL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(); got != http.StatusOK {
		t.Fatalf("download before delete = %d, want 200", got)
	}
	a.request(http.MethodDelete, "/api/artifacts/"+page.ID, nil, http.StatusOK)
	if got := status(); got != http.StatusNotFound {
		t.Fatalf("download of soft-deleted artifact with a valid cap = %d, want 404", got)
	}
	a.request(http.MethodPost, "/api/artifacts/"+page.ID+"/restore", map[string]any{}, http.StatusOK)
	if got := status(); got != http.StatusOK {
		t.Fatalf("download after restore = %d, want 200", got)
	}
}
