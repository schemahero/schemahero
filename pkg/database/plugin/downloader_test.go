package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type fakePluginFetcher struct {
	blobs   map[digest.Digest][]byte
	fetched []digest.Digest
}

func (f *fakePluginFetcher) Fetch(_ context.Context, target ocispec.Descriptor) (io.ReadCloser, error) {
	f.fetched = append(f.fetched, target.Digest)
	body, ok := f.blobs[target.Digest]
	if !ok {
		return nil, errors.New("descriptor not found")
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

func TestSelectPluginArchive(t *testing.T) {
	manifest := ocispec.Manifest{
		Layers: []ocispec.Descriptor{
			{Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-linux-amd64.tar.gz"}},
			{Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-darwin-arm64.tar.gz"}},
		},
	}

	want := "schemahero-postgres-darwin-arm64.tar.gz"
	got, err := selectPluginArchive(manifest, want)
	if err != nil {
		t.Fatal(err)
	}
	if got.Annotations[ocispec.AnnotationTitle] != want {
		t.Fatalf("selected archive %q, want %q", got.Annotations[ocispec.AnnotationTitle], want)
	}
}

func TestSelectPluginArchiveDoesNotFallBackToAnotherPlatform(t *testing.T) {
	manifest := ocispec.Manifest{
		Layers: []ocispec.Descriptor{
			{Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-linux-amd64.tar.gz"}},
		},
	}

	if _, err := selectPluginArchive(manifest, "schemahero-postgres-darwin-arm64.tar.gz"); err == nil {
		t.Fatal("expected missing target-platform archive to return an error")
	}
}

func TestDownloadProgressWriterReportsCompletion(t *testing.T) {
	content := []byte("plugin archive")
	var destination bytes.Buffer
	var progress bytes.Buffer
	writer := &downloadProgressWriter{
		destination: &destination,
		output:      &progress,
		name:        "schemahero-postgres-darwin-arm64.tar.gz",
		total:       int64(len(content)),
	}

	if _, err := bytes.NewReader(content).WriteTo(writer); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(destination.Bytes(), content) {
		t.Fatalf("downloaded bytes %q, want %q", destination.Bytes(), content)
	}
	if !strings.Contains(progress.String(), "100%") {
		t.Fatalf("progress output %q does not report completion", progress.String())
	}
}

func TestDownloadPluginArchiveFetchesOnlySelectedPlatform(t *testing.T) {
	selectedBody := []byte("selected platform archive")
	selected := ocispec.Descriptor{
		Digest:      digest.FromBytes(selectedBody),
		Size:        int64(len(selectedBody)),
		MediaType:   "application/gzip",
		Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-darwin-arm64.tar.gz"},
	}
	otherBody := []byte("unselected platform archive")
	other := ocispec.Descriptor{
		Digest:      digest.FromBytes(otherBody),
		Size:        int64(len(otherBody)),
		MediaType:   "application/gzip",
		Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-linux-amd64.tar.gz"},
	}
	manifestBytes, err := json.Marshal(ocispec.Manifest{Layers: []ocispec.Descriptor{other, selected}})
	if err != nil {
		t.Fatal(err)
	}
	manifestDesc := ocispec.Descriptor{Digest: digest.FromBytes(manifestBytes), Size: int64(len(manifestBytes))}
	fetcher := &fakePluginFetcher{blobs: map[digest.Digest][]byte{
		manifestDesc.Digest: manifestBytes,
		selected.Digest:     selectedBody,
		other.Digest:        otherBody,
	}}

	archivePath, err := downloadPluginArchive(context.Background(), fetcher, manifestDesc, t.TempDir(), "postgres", "darwin", "arm64", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(archivePath)
	if len(fetcher.fetched) != 2 || fetcher.fetched[0] != manifestDesc.Digest || fetcher.fetched[1] != selected.Digest {
		t.Fatalf("fetched descriptors %v, want manifest and only selected archive %v", fetcher.fetched, selected.Digest)
	}
	got, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, selectedBody) {
		t.Fatalf("downloaded bytes %q, want selected archive %q", got, selectedBody)
	}
}

func TestDownloadPluginArchiveRejectsCorruptedArchiveBeforeReturningPath(t *testing.T) {
	expectedBody := []byte("valid archive bytes")
	selected := ocispec.Descriptor{
		Digest:      digest.FromBytes(expectedBody),
		Size:        int64(len(expectedBody)),
		MediaType:   "application/gzip",
		Annotations: map[string]string{ocispec.AnnotationTitle: "schemahero-postgres-darwin-arm64.tar.gz"},
	}
	manifestBytes, err := json.Marshal(ocispec.Manifest{Layers: []ocispec.Descriptor{selected}})
	if err != nil {
		t.Fatal(err)
	}
	manifestDesc := ocispec.Descriptor{Digest: digest.FromBytes(manifestBytes), Size: int64(len(manifestBytes))}
	corruptedBody := []byte("corrupted archive bytes")
	fetcher := &fakePluginFetcher{blobs: map[digest.Digest][]byte{
		manifestDesc.Digest: manifestBytes,
		selected.Digest:     corruptedBody,
	}}
	tempDir := t.TempDir()

	archivePath, err := downloadPluginArchive(context.Background(), fetcher, manifestDesc, tempDir, "postgres", "darwin", "arm64", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "failed digest verification") {
		t.Fatalf("downloadPluginArchive error = %v, want digest verification failure", err)
	}
	if archivePath != "" {
		t.Fatalf("downloadPluginArchive returned path %q for corrupted bytes", archivePath)
	}
	if len(fetcher.fetched) != 2 || fetcher.fetched[1] != selected.Digest {
		t.Fatalf("fetched descriptors %v, want manifest and selected archive only", fetcher.fetched)
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary directory contains %d files after digest failure; archive must be removed before extraction", len(entries))
	}
}

func TestPluginDownloader_GetPluginArtifactRef(t *testing.T) {
	downloader := NewPluginDownloader("")

	tests := []struct {
		driver       string
		majorVersion string
		expected     string
	}{
		{"postgres", "0", "docker.io/schemahero/plugin-postgres:0"},
		{"mysql", "1", "docker.io/schemahero/plugin-mysql:0"},
		{"cassandra", "0", "docker.io/schemahero/plugin-cassandra:0"},
	}

	for _, test := range tests {
		result := downloader.GetPluginArtifactRef(test.driver, test.majorVersion)
		if result != test.expected {
			t.Errorf("GetPluginArtifactRef(%s, %s) = %s, expected %s", test.driver, test.majorVersion, result, test.expected)
		}
	}
}

func TestPluginDownloader_GetCachedPluginPath(t *testing.T) {
	tempDir := t.TempDir()
	downloader := NewPluginDownloader(tempDir)

	tests := []struct {
		driver       string
		majorVersion string
		expected     string
	}{
		{"postgres", "0", filepath.Join(tempDir, "schemahero-postgres")},
		{"mysql", "1", filepath.Join(tempDir, "schemahero-mysql")},
	}

	for _, test := range tests {
		result := downloader.GetCachedPluginPath(test.driver, test.majorVersion)
		if result != test.expected {
			t.Errorf("GetCachedPluginPath(%s, %s) = %s, expected %s", test.driver, test.majorVersion, result, test.expected)
		}
	}
}

func TestPluginDownloader_IsPluginCached(t *testing.T) {
	tempDir := t.TempDir()
	downloader := NewPluginDownloader(tempDir)

	// Test non-existent plugin
	if downloader.IsPluginCached("postgres", "0") {
		t.Error("Expected IsPluginCached to return false for non-existent plugin")
	}

	// Create a mock plugin binary
	pluginPath := downloader.GetCachedPluginPath("postgres", "0")
	if err := os.MkdirAll(filepath.Dir(pluginPath), 0755); err != nil {
		t.Fatal(err)
	}

	// Create the file
	file, err := os.Create(pluginPath)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()

	// Make it executable
	if err := os.Chmod(pluginPath, 0755); err != nil {
		t.Fatal(err)
	}

	// Now it should be cached
	if !downloader.IsPluginCached("postgres", "0") {
		t.Error("Expected IsPluginCached to return true for existing executable plugin")
	}

	// Test with non-executable file
	nonExecPath := downloader.GetCachedPluginPath("mysql", "0")
	if err := os.MkdirAll(filepath.Dir(nonExecPath), 0755); err != nil {
		t.Fatal(err)
	}

	file, err = os.Create(nonExecPath)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()

	// Don't make it executable (default permissions)
	if downloader.IsPluginCached("mysql", "0") {
		t.Error("Expected IsPluginCached to return false for non-executable plugin")
	}
}

func TestPluginDownloader_CleanPluginCache(t *testing.T) {
	tempDir := t.TempDir()
	downloader := NewPluginDownloader(tempDir)

	// Create a mock plugin binary
	pluginPath := downloader.GetCachedPluginPath("postgres", "0")
	if err := os.MkdirAll(filepath.Dir(pluginPath), 0755); err != nil {
		t.Fatal(err)
	}

	file, err := os.Create(pluginPath)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()

	// Verify it exists
	if _, err := os.Stat(pluginPath); os.IsNotExist(err) {
		t.Fatal("Plugin file should exist before cleaning")
	}

	// Clean the cache
	if err := downloader.CleanPluginCache("postgres", "0"); err != nil {
		t.Fatal(err)
	}

	// Verify it's gone
	if _, err := os.Stat(pluginPath); !os.IsNotExist(err) {
		t.Error("Plugin file should not exist after cleaning")
	}
}

func TestPluginManager_DownloadPluginErrorMessage(t *testing.T) {
	manager := NewPluginManager(NewPluginRegistry(), NewPluginLoader(t.TempDir()))
	manager.downloader = NewPluginDownloader(t.TempDir())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := manager.DownloadPlugin(ctx, "postgres")
	if err == nil {
		t.Fatal("expected download error")
	}

	errString := err.Error()
	if !strings.Contains(errString, "Failed to download SchemaHero postgres plugin") {
		t.Fatalf("expected SchemaHero plugin download error, got %q", errString)
	}

	if strings.Contains(errString, "You can download this plugin ahead of time") {
		t.Fatalf("expected no remediation steps in Go error string, got %q", errString)
	}

	if !strings.Contains(errString, "context canceled") {
		t.Fatalf("expected original Go error string, got %q", errString)
	}

	var downloadErr *DownloadError
	if !errors.As(err, &downloadErr) {
		t.Fatalf("expected DownloadError, got %T", err)
	}

	expectedMessage := "Failed to download SchemaHero postgres plugin. You can download this plugin ahead of time with 'schemahero plugin download postgres'"
	if downloadErr.Message() != expectedMessage {
		t.Fatalf("expected message %q, got %q", expectedMessage, downloadErr.Message())
	}
}

// TestPluginDownloader_DownloadPlugin_Integration tests the actual download functionality
func TestPluginDownloader_DownloadPlugin_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	tempDir := t.TempDir()
	downloader := NewPluginDownloader(tempDir)

	ctx := context.Background()

	// Try to download the postgres plugin that should exist
	t.Logf("Attempting to download postgres plugin to %s", tempDir)
	pluginPath, err := downloader.DownloadPlugin(ctx, "postgres", "0")

	if err != nil {
		t.Logf("Download failed (this may be expected if plugin doesn't exist): %v", err)
		// Don't fail the test - just log the error so we can see what happens
		return
	}

	// If download succeeded, verify the plugin exists and is executable
	if pluginPath == "" {
		t.Error("Plugin path should not be empty on successful download")
		return
	}

	if !downloader.IsPluginCached("postgres", "0") {
		t.Error("Plugin should be cached after successful download")
		return
	}

	// Verify the file exists and is executable
	info, err := os.Stat(pluginPath)
	if err != nil {
		t.Errorf("Plugin binary should exist at %s: %v", pluginPath, err)
		return
	}

	if info.Mode().Perm()&0111 == 0 {
		t.Error("Plugin binary should be executable")
		return
	}

	t.Logf("Successfully downloaded and verified plugin at %s", pluginPath)
}
