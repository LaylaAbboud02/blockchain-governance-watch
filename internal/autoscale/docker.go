package autoscale

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WorkerService is the only service the autoscaler scales: the plain-HTTP
// worker. browser-worker and every other service are never touched.
const WorkerService = "worker"

// commandTimeout bounds a Docker command; a scale-down waits for the
// workers' 15 s stop grace period.
const commandTimeout = 90 * time.Second

// projectName is Docker Compose's rule for project names.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidateProject rejects an empty or invalid Compose project name.
func ValidateProject(p string) error {
	if !projectName.MatchString(p) {
		return fmt.Errorf("project %q is not a valid Compose project name", p)
	}
	return nil
}

// Runner runs a command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner runs real commands.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// DockerCompose is the Compose implementation for one project, run with
// the same Compose and env files the project was started with.
type DockerCompose struct {
	Project      string
	ComposeFiles []string
	EnvFile      string // optional
	Run          Runner
}

func (d DockerCompose) compose(args ...string) []string {
	a := []string{"compose", "-p", d.Project}
	if d.EnvFile != "" {
		a = append(a, "--env-file", d.EnvFile)
	}
	for _, f := range d.ComposeFiles {
		a = append(a, "-f", f)
	}
	return append(a, args...)
}

// RunningWorkers counts running containers labelled with this project and
// the worker service (docker ps, not the health heartbeats).
func (d DockerCompose) RunningWorkers(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := d.Run(ctx, "docker", "ps", "-q", "--no-trunc",
		"--filter", "label=com.docker.compose.project="+d.Project,
		"--filter", "label=com.docker.compose.service="+WorkerService,
		"--filter", "status=running")
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(out)), nil
}

// APIAddress asks Compose for the host port published by THIS project's api
// container, so the metrics cannot come from another project's API.
func (d DockerCompose) APIAddress(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := d.Run(ctx, "docker", d.compose("port", "api", "8080")...)
	if err != nil {
		return "", err
	}
	addr := strings.TrimSpace(out)
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("unexpected api port %q: %w", addr, err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("unexpected api port %q", addr)
	}
	if host == "0.0.0.0" || host == "::" || host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

// ImagesPresent lists the images Compose would use for the worker service
// (and its dependencies: "config --images worker" includes them) and checks
// that each exists locally. Compose builds or pulls an image only when it is
// missing, so a scaling command after this check uses the existing images,
// unless an image is deleted concurrently in between (a preflight check, not
// an absolute guarantee).
//
// This replaces "up --no-build": Compose v2.2.1 rejects --no-build for a
// service that has "build:" but no "image:" ('invalid service "worker".
// Must specify either image or build'), which every service built from
// this repository is.
func (d DockerCompose) ImagesPresent(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, err := d.Run(ctx, "docker", d.compose("config", "--images", WorkerService)...)
	if err != nil {
		return err
	}
	images := strings.Fields(out)
	if len(images) == 0 {
		return fmt.Errorf("compose listed no image for %s", WorkerService)
	}
	var missing []string
	for _, image := range images {
		// Any error, not only "No such image", fails closed.
		if _, err := d.Run(ctx, "docker", "image", "inspect", "-f", "{{.Id}}", image); err != nil {
			missing = append(missing, image)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("image(s) not confirmed present locally (build them first): %s", strings.Join(missing, ", "))
	}
	return nil
}

// ScaleWorkers runs "docker compose up" for the worker service only:
// --no-deps starts no other service, --no-recreate keeps the running
// workers, and -t 15 gives a removed worker its full stop grace period
// (D-56). Call ImagesPresent first: with every image present, Compose
// neither builds nor pulls.
func (d DockerCompose) ScaleWorkers(ctx context.Context, n int) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	_, err := d.Run(ctx, "docker", d.compose("up", "-d", "--no-deps", "--no-recreate", "-t", "15",
		"--scale", WorkerService+"="+strconv.Itoa(n), WorkerService)...)
	return err
}
