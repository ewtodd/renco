package server_test

// model.list reads the catalog once per call even when that lookup fails, and
// an attach warning goes only to the client that attaches.
import (
	"testing"
	"time"

	"github.com/ewtodd/son-of-anton/daemon/internal/fakellm"
)

func TestModelListUsesOneCatalogLookupWhenItFails(t *testing.T) {
	fake := fakellm.New(t)
	fake.SetModelsStatus(500)
	h := newHarness(t, fake, "")
	c := h.dial()
	asked := fake.ModelRequests()

	res := c.ok("model.list", map[string]any{})
	if boolField(res, "statuses") {
		t.Fatalf("statuses = true after a failed catalog: %v", res)
	}
	rows := objs(res, "models")
	if len(rows) != 2 {
		t.Fatalf("the configured routes survive a failed catalog: %v", rows)
	}
	if n := fake.ModelRequests(); n != asked+1 {
		t.Fatalf("/models requests = %d, want one more than %d", n, asked)
	}
}

func TestAttachingToADownModelWarnsOnlyTheAttachingClient(t *testing.T) {
	fake := fakellm.New(t)
	modelStatuses(fake, []string{"other-model"}, []string{"test-model"})
	h := newHarness(t, fake, "")
	c1 := h.dial()
	id := c1.create(t.TempDir())
	c1.attach(id, "viewer")
	if n := c1.await("notice"); str(n, "text") != "test-model is not being served; pick another model" {
		t.Fatalf("viewer attach notice = %v", n)
	}

	c2 := h.dial()
	c2.attach(id, "driver")
	if n := c2.await("notice"); str(n, "text") != "test-model is not being served; pick another model" {
		t.Fatalf("driver attach notice = %v", n)
	}
	c1.none("notice", 200*time.Millisecond)
}
