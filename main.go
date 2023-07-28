package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"

	"os"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
)

const IndexPage = `
<html>
<head><title>EGO Container Log Viewer</title></head>
<body>
  <h3>Minimal docker log viewer</h3>
	{{ range . }}
		<a href="/logs/{{ . }}">{{ . }} logs</a>
	{{end }}
</body>
</html>
`

var IndexTemplate *template.Template

var ContainerIdCache = map[string]string{}

// A whitelist of allowed container names, set via CONTAINER_WHITELIST
var ValidContainerNames []string

// TODO: this would be nice to setup with MAUL/Discord
var AuthUsername string = os.Getenv("AUTH_USERNAME")
var AuthPassword string = os.Getenv("AUTH_PASSWORD")

func HandleIndex(w http.ResponseWriter, r *http.Request) {
	if err := IndexTemplate.Execute(w, ValidContainerNames); err != nil {
		fmt.Errorf("Failed to execute template: %v", err)
	}
}

func HandleLogs(w http.ResponseWriter, r *http.Request, docker *client.Client) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		io.WriteString(w, "Invalid HTTP Method")
		return
	}

	queryParams := r.URL.Query()
	tailAmount := queryParams.Get("amount")
	if tailAmount == "" {
		tailAmount = "500"
	}

	val, err := strconv.Atoi(tailAmount)
	if err != nil || (val <= 0 || val > 10000) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, "Invalid amount specified, must be > 0 and < 10000")
		return
	}

	follow := true
	if val := queryParams.Get("follow"); val == "f" {
		follow = false
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		io.WriteString(w, "Failed to open writer\n")
		return
	}

	containerId := ""

	path := r.URL.Path

	if strings.HasPrefix(path, "/logs/") {
		name := path[6:]

		// NOTE(pixel): This method checks the container whitelist to avoid arbitrary reads, so it is safe.
		containerId = GetContainerIdByName(docker, name)
	}

	if containerId == "" {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, "Failed to find container, it may not be running. Try refreshing if it should be up.\n")
		return
	}

	reader, err := GetContainerLogReader(docker, containerId, follow, tailAmount)

	// We failed to read the logs once, cache could be bad.
	// TODO: this should retry once instead of failing.
	if err != nil {
		if _, ok := ContainerIdCache[containerId]; ok {
			delete(ContainerIdCache, containerId)
		}

		fmt.Printf("Failed to read docker logs: %s\n", err)
		io.WriteString(w, "Failed to read logs, the container may not be running.")
		return
	}
	defer reader.Close()

	// When the client connection ends, we should not continue reading.
	notify := w.(http.CloseNotifier).CloseNotify()
	go func() {
		<-notify
		reader.Close()
	}()

	hdr := make([]byte, 8)
	for {
		// The first 8 bytes are a HEADER
		_, err := reader.Read(hdr)
		if err != nil {
			break
		}

		// Then the size of the log line
		count := binary.BigEndian.Uint32(hdr[4:])
		dat := make([]byte, count)

		// now we can read the data
		_, err = reader.Read(dat)
		if err != nil {
			dat = nil
			break
		}

		w.Write(dat)
		flusher.Flush()

		dat = nil
	}

	hdr = nil
}

func main() {
	IndexTemplate = template.Must(template.New("index").Parse(IndexPage))
	if IndexTemplate == nil {
		fmt.Errorf("Failed to load index template string\n")
		os.Exit(1)
	}

	if AuthUsername == "" || AuthPassword == "" {
		fmt.Printf("No valid auth specified, set AUTH_USERNAME and AUTH_PASSWORD (required)\n")
		os.Exit(1)
	}

	container_names := strings.Split(os.Getenv("CONTAINER_WHITELIST"), ",")
	for _, name := range container_names {
		if val := strings.TrimSpace(name); val != "" {
			ValidContainerNames = append(ValidContainerNames, val)
		}
	}

	if len(ValidContainerNames) == 0 {
		fmt.Printf("No valid container names specified in whitelist (CONTAINER_WHITELIST)\n")
		os.Exit(1)
	}

	fmt.Printf("Found %d container names in whitelist\n", len(ValidContainerNames))

	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		fmt.Printf("Failed to connect to docker socket: %s\n", err)
		os.Exit(1)
	}
	defer cli.Close()

	mux := http.NewServeMux()

	mux.HandleFunc("/", basicAuth(HandleIndex))
	mux.HandleFunc("/logs/", basicAuth(func(w http.ResponseWriter, r *http.Request) {
		HandleLogs(w, r, cli)
	}))

	srv := &http.Server{
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 2 * time.Second,
		Addr:              ":80",
		Handler:           mux,
	}

	fmt.Printf("Listening on :80\n")
	err = srv.ListenAndServe()
	if err != nil {
		fmt.Printf("Failed to start http server: %s\n", err)
		os.Exit(1)
	}
}

func basicAuth(next http.HandlerFunc) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if ok {
			if username == AuthUsername && password == AuthPassword {
				next.ServeHTTP(w, r)
				return
			}
		}

		w.Header().Set("WWW-Authenticate", `Basic realm="restricted", charset="UTF-8"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	})
}

func GetContainerLogReader(client *client.Client, containerId string, follow bool, tailAmount string) (io.ReadCloser, error) {
	reader, err := client.ContainerLogs(context.Background(), containerId, types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     follow,
		Tail:       tailAmount,
	})

	if err != nil {
		return nil, err
	}

	return reader, nil
}

func GetContainerIdByName(client *client.Client, containerName string) string {
	// It was in the cache, we don't need to lookup.
	if val, found := ContainerIdCache[containerName]; found {
		return val
	}

	// Check if we are even allowed to read this name
	ok := false
	for _, v := range ValidContainerNames {
		if v == containerName {
			ok = true
			break
		}
	}

	if !ok {
		return ""
	}

	// NOTE(pixel): not fully ideal, but we need the container id to read the logs, which can change at any time.
	// This could maybe listen for start/stop events and update like that but for this, who cares.
	containers, err := client.ContainerList(context.Background(), types.ContainerListOptions{})
	if err != nil {
		fmt.Printf("Failed to read containers: %s\n", err)
		return ""
	}

	for _, container := range containers {
		for _, name := range container.Names {
			if strings.HasPrefix(name, "/") {
				name = name[1:]
			}

			if containerName == name {
				ContainerIdCache[name] = container.ID
				return container.ID
			}
		}
	}

	return ""
}
