package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/duc256/infraforge/internal/monitor"
	"github.com/duc256/infraforge/internal/telemetry"
)

const maxStatsBytes = 256 << 10

// engineClient talks to the engine's local socket directly. The CLI's "docker
// stats" offers neither cumulative counters nor throttling data.
func (r *Runtime) engineClient() *http.Client {
	r.engineOnce.Do(func() {
		r.engine = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				if r.endpoint == "" {
					return nil, errors.New("preflight has not selected an engine")
				}
				return dialEngine(ctx, r.endpoint)
			},
			MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second,
		}}
	})
	return r.engine
}

// ContainerStats implements monitor.Source for one exact container ID.
func (r *Runtime) ContainerStats(ctx context.Context, id string) (monitor.ContainerSample, error) {
	var raw struct {
		ID       string
		Read     time.Time
		CPUStats struct {
			CPUUsage struct {
				Total  uint64 `json:"total_usage"`
				User   uint64 `json:"usage_in_usermode"`
				Kernel uint64 `json:"usage_in_kernelmode"`
			} `json:"cpu_usage"`
			Throttling struct {
				Periods          uint64
				ThrottledPeriods uint64 `json:"throttled_periods"`
				ThrottledTime    uint64 `json:"throttled_time"`
			} `json:"throttling_data"`
		} `json:"cpu_stats"`
		MemoryStats struct {
			Usage uint64
			Stats struct {
				InactiveFile uint64 `json:"inactive_file"`
			}
		} `json:"memory_stats"`
	}
	target := "http://docker/v1.41/containers/" + url.PathEscape(id) + "/stats?stream=false&one-shot=true"
	if err := getJSON(ctx, r.engineClient(), target, &raw); err != nil {
		return monitor.ContainerSample{}, err
	}
	// The request names the container. Docker 28 leaves the ID out of the answer.
	if raw.ID != "" && raw.ID != id {
		return monitor.ContainerSample{}, errors.New("engine answered for a different container")
	}
	// A stopped container reports zeros; that is missing data, not idleness.
	if raw.Read.IsZero() || raw.CPUStats.CPUUsage.Total == 0 || raw.MemoryStats.Usage == 0 {
		return monitor.ContainerSample{}, errors.New("container is not running")
	}
	t := raw.CPUStats.Throttling
	return monitor.ContainerSample{
		Read: raw.Read, CPU: time.Duration(raw.CPUStats.CPUUsage.Total),
		UserCPU: time.Duration(raw.CPUStats.CPUUsage.User), KernelCPU: time.Duration(raw.CPUStats.CPUUsage.Kernel),
		Periods: t.Periods, ThrottledPeriods: t.ThrottledPeriods, Throttled: time.Duration(t.ThrottledTime),
		Memory: raw.MemoryStats.Usage - min(raw.MemoryStats.Usage, raw.MemoryStats.Stats.InactiveFile),
	}, nil
}

// ServiceStats implements monitor.Source through the run's balancer.
func (r *Runtime) ServiceStats(ctx context.Context, baseURL string) (telemetry.Stack, error) {
	var s telemetry.Stack
	return s, getJSON(ctx, r.probe, baseURL+telemetry.Path, &s)
}

// Ready checks the balancer, every replica and the database behind them.
func (r *Runtime) Ready(ctx context.Context, baseURL string) error {
	return checkReady(ctx, r.probe, baseURL+"/readyz")
}

func getJSON(ctx context.Context, c *http.Client, target string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxStatsBytes)).Decode(dst)
}
