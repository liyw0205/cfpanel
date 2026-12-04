package tunnel

import (
	"context"
	"errors"
	"time"

	"github.com/liyw0205/cfpanel/internal/cloudflared"
)

func (m *Manager) waitRemoteDrain(ctx context.Context, id string) (*cloudflared.RemoteTunnel, error) {
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(m.drainInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		snapshot, err := m.account.Refresh(ctx)
		if err != nil {
			return nil, err
		}
		var remote *cloudflared.RemoteTunnel
		for _, item := range snapshot.Items {
			if item.ID == id {
				remote = &item
				break
			}
		}
		if remote == nil || remote.Connections == 0 {
			return remote, nil
		}
	}
	return nil, errors.New("active_remote_connections: remote connectors remain active after local stop")
}
