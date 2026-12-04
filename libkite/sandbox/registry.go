package sandbox

import (
	"fmt"
	"runtime"
	"slices"
	"sync"
)

// Driver name constants for standard sandbox backends.
const (
	DriverDefault      = "default"
	DriverAuto         = "auto"
	DriverLandlock     = "landlock"
	DriverSeatbelt     = "seatbelt"
	DriverWindows      = "windows"
	DriverAppContainer = "appcontainer"
	DriverPodman       = "podman"
	DriverDocker       = "docker"
	DriverNerdctl      = "nerdctl"
	DriverGVisor       = "gvisor"
)

func normalizeDriverName(name string) string {
	if name == DriverAppContainer {
		return DriverWindows
	}
	return name
}

// Registry manages available sandbox drivers in a thread-safe manner.
type Registry struct {
	mu      sync.RWMutex
	drivers map[string]Driver
}

// NewRegistry creates an empty sandbox driver registry.
func NewRegistry() *Registry {
	return &Registry{
		drivers: make(map[string]Driver),
	}
}

var defaultRegistry = NewRegistry()

// Register adds a sandbox driver to the default global registry.
func Register(driver Driver) {
	defaultRegistry.Register(driver)
}

// Unregister removes a driver by name from the default global registry.
func Unregister(name string) {
	defaultRegistry.Unregister(name)
}

// Get retrieves a driver by name from the default global registry.
func Get(name string) (Driver, error) {
	return defaultRegistry.Get(name)
}

// List returns a sorted list of registered driver names from the default global registry.
func List() []string {
	return defaultRegistry.List()
}

// AutoDetect returns the preferred available driver for the current host OS.
func AutoDetect() (Driver, error) {
	return defaultRegistry.AutoDetect()
}

// Resolve resolves a driver name (supporting "default" and "auto" aliases)
// to a usable Driver instance from the default global registry.
func Resolve(name string) (Driver, error) {
	return defaultRegistry.Resolve(name)
}

// Register adds a sandbox driver to the registry.
func (r *Registry) Register(driver Driver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if driver != nil {
		r.drivers[driver.Name()] = driver
	}
}

// Unregister removes a driver by name from the registry.
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.drivers, normalizeDriverName(name))
}

// Get retrieves a driver by name.
func (r *Registry) Get(name string) (Driver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	d, ok := r.drivers[normalizeDriverName(name)]
	if !ok {
		return nil, fmt.Errorf("sandbox: driver %q not registered", name)
	}
	return d, nil
}

// List returns a sorted slice of all registered driver names.
func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.drivers))
	for name := range r.drivers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// AutoDetect selects the preferred driver for the current operating system.
func (r *Registry) AutoDetect() (Driver, error) {
	// Snapshot candidate drivers before invoking Available() so external probes
	// never execute while holding r.mu.
	var order []string
	switch runtime.GOOS {
	case "linux":
		order = []string{DriverLandlock, DriverGVisor, DriverPodman, DriverDocker}
	case "darwin":
		order = []string{DriverSeatbelt, DriverPodman, DriverDocker}
	case "windows":
		order = []string{DriverWindows, DriverDocker, DriverPodman}
	}
	order = append(order, DriverLandlock, DriverSeatbelt, DriverWindows, DriverPodman, DriverDocker, DriverNerdctl, DriverGVisor)

	r.mu.RLock()
	seen := make(map[string]bool, len(order))
	candidates := make([]Driver, 0, len(r.drivers))
	for _, name := range order {
		if seen[name] {
			continue
		}
		seen[name] = true
		if d, ok := r.drivers[name]; ok {
			candidates = append(candidates, d)
		}
	}
	r.mu.RUnlock()

	for _, d := range candidates {
		if d.Available() {
			return d, nil
		}
	}

	return nil, fmt.Errorf("sandbox: no usable sandbox driver available on %s", runtime.GOOS)
}

// Resolve resolves a driver name (supporting "default" and "auto" aliases)
// to a usable Driver instance.
func (r *Registry) Resolve(name string) (Driver, error) {
	if name == "" || name == DriverDefault || name == DriverAuto {
		return r.AutoDetect()
	}
	d, err := r.Get(name)
	if err != nil {
		return nil, err
	}
	if !d.Available() {
		return nil, fmt.Errorf("sandbox: driver %q is not available on %s", name, runtime.GOOS)
	}
	return d, nil
}
