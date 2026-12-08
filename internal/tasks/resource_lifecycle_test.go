package tasks

import "testing"

func TestResourceLifecycleBlocksCrossProfileApplicationWrites(t *testing.T) {
	for _, resource := range []string{"apps.resources.preview", "apps.resources.delete", "apps.resources.verify", "apps.resources.register", "apps.resources.create"} {
		for _, app := range []string{"apps.worker.create", "apps.worker.update", "apps.worker.deployments.rollback", "apps.pages.config.save", "apps.pages.deploy", "apps.token.set", "apps.refresh", "backup.restore", "cloudflare.api-token.set"} {
			if !resourceConflict(resource, app) || !resourceConflict(app, resource) {
				t.Fatal("resource/application task conflict missing", resource, app)
			}
		}
	}
}
