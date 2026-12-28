package axon

import (
	"context"
	"os"
	"strings"
	"testing"
)

// StepWithImages records the paths on the user message and the model receives
// them in its request.
func TestStepWithImagesRecordsPaths(t *testing.T) {
	cfg := noToolsConfig(t)
	model := newQueueModel(scriptedReply{msg: finalMsg("a cat")})
	cfg.Model = model
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.StepWithImages(context.Background(), "look", []string{"/tmp/cat.jpg"}); err != nil {
		t.Fatal(err)
	}
	var user *Msg
	for i := range a.session.Messages {
		if a.session.Messages[i].Role == "user" {
			user = &a.session.Messages[i]
		}
	}
	if user == nil || len(user.Images) != 1 || user.Images[0] != "/tmp/cat.jpg" {
		t.Fatalf("user message = %+v", user)
	}
	data, _ := os.ReadFile(a.SessionPath())
	if !strings.Contains(string(data), `"images"`) {
		t.Fatal("the session log does not record the attachment")
	}
	reqs := model.reqs()
	found := false
	for _, m := range reqs[len(reqs)-1].Messages {
		if len(m.Images) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("the model's request has no image")
	}
}
