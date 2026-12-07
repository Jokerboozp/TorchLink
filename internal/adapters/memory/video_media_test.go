package memory

import (
	"iot-platform/internal/repositorytest"
	"testing"
)

func TestVideoMediaRetries(t *testing.T) { repositorytest.VideoMediaRetries(t, NewRepository()) }

func TestVideoEventFilter(t *testing.T) { repositorytest.VideoEventFilter(t, NewRepository()) }

func TestRecentDeviceMessages(t *testing.T) {
	repositorytest.RecentDeviceMessages(t, NewRepository())
}
