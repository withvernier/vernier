package desk

import (
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

type lazySharedPG struct {
	once    sync.Once
	cluster *sharedPGCluster
	err     error
	start   func() (*sharedPGCluster, error)
}

func (l *lazySharedPG) ensure() (*sharedPGCluster, error) {
	l.once.Do(func() {
		if l.start != nil {
			l.cluster, l.err = l.start()
		}
	})
	return l.cluster, l.err
}

var defaultSharedPG = &lazySharedPG{
	start: func() (*sharedPGCluster, error) {
		cluster, err := startSharedPGCluster()
		if err == nil && cluster != nil {
			if err := os.Setenv("VRN_PG_BIN", cluster.ShimBin()); err != nil {
				cluster.Close()
				return nil, err
			}
			cluster.Prewarm()
			sharedPG = cluster
			watchSharedPGSignals()
		}
		return cluster, err
	},
}

func ensureSharedPGCluster() (*sharedPGCluster, error) {
	return defaultSharedPG.ensure()
}

func shouldSkipSharedPGBoot(short bool, getenv func(string) string) bool {
	if short {
		return true
	}
	if getenv == nil {
		return false
	}
	v := strings.TrimSpace(getenv("VRN_SKIP_PG_TESTS"))
	return v == "1" || strings.EqualFold(v, "true")
}

func watchSharedPGSignals() func() {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		stopSharedPGCluster()
		code := 130
		if s, ok := sig.(syscall.Signal); ok {
			code = 128 + int(s)
		}
		os.Exit(code)
	}()
	return func() { signal.Stop(sigCh) }
}

func TestLazyPGShortSkipsClusterBoot(t *testing.T) {
	cases := []struct {
		name  string
		short bool
		env   string
		want  bool
	}{
		{name: "short_mode", short: true, env: "", want: true},
		{name: "short_with_zero_env", short: true, env: "0", want: true},
		{name: "default_mode", short: false, env: "", want: false},
		{name: "skip_env_1", short: false, env: "1", want: true},
		{name: "skip_env_true", short: false, env: "true", want: true},
		{name: "skip_env_TRUE_padded", short: false, env: " TRUE ", want: true},
		{name: "skip_env_0", short: false, env: "0", want: false},
		{name: "skip_env_false", short: false, env: "false", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldSkipSharedPGBoot(tc.short, func(key string) string {
				if key == "VRN_SKIP_PG_TESTS" {
					return tc.env
				}
				return ""
			})
			if got != tc.want {
				t.Fatalf("shouldSkipSharedPGBoot(short=%v, env=%q) = %v, want %v", tc.short, tc.env, got, tc.want)
			}
		})
	}
	if shouldSkipSharedPGBoot(false, nil) {
		t.Fatal("shouldSkipSharedPGBoot(false, nil) = true, want false")
	}

	// Verify lazySharedPG runs its starter at most once under concurrent callers
	// and never runs when skipped.
	var starts atomic.Int32
	stubCluster := &sharedPGCluster{}
	ctrl := &lazySharedPG{
		start: func() (*sharedPGCluster, error) {
			starts.Add(1)
			return stubCluster, nil
		},
	}
	if shouldSkipSharedPGBoot(true, nil) && starts.Load() != 0 {
		t.Fatalf("starter called %d times before ensure", starts.Load())
	}
	const workers = 4
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := ctrl.ensure()
			if err != nil || got != stubCluster {
				t.Errorf("ensure() = (%v, %v), want (%v, nil)", got, err, stubCluster)
			}
		}()
	}
	wg.Wait()
	if starts.Load() != 1 {
		t.Fatalf("lazySharedPG starter called %d times, want 1", starts.Load())
	}

	if shouldSkipSharedPGBoot(testing.Short(), os.Getenv) && sharedPG != nil {
		t.Fatal("expected sharedPG to remain nil when TestMain skips PG cluster boot")
	}
}

func TestSharedPGPoolConfig(t *testing.T) {
	if sharedPGReadyProjDBBuf != 6 {
		t.Fatalf("sharedPGReadyProjDBBuf = %d, want 6", sharedPGReadyProjDBBuf)
	}
	if sharedPGDropChBuf < 64 {
		t.Fatalf("sharedPGDropChBuf = %d, want >= 64", sharedPGDropChBuf)
	}
	if sharedPGDropWorkers < 1 {
		t.Fatalf("sharedPGDropWorkers = %d, want >= 1", sharedPGDropWorkers)
	}
	if sharedPG != nil {
		ready, drops := sharedPG.Capacities()
		if got := ready; got != sharedPGReadyProjDBBuf {
			t.Fatalf("cap(sharedPG.readyProjDBs) = %d, want %d", got, sharedPGReadyProjDBBuf)
		}
		if got := drops; got != sharedPGDropChBuf {
			t.Fatalf("cap(sharedPG.dropCh) = %d, want %d", got, sharedPGDropChBuf)
		}
	}
}
