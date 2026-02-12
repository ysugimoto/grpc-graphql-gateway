package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
)

// Upload represents a file uploaded via the GraphQL multipart request spec
// (Apollo Upload). Resolvers receive this struct when a variable is mapped
// to an uploaded file.
type Upload struct {
	// File is the opened multipart file handle.
	File multipart.File
	// Header contains the file metadata (name, size, MIME type, …).
	Header *multipart.FileHeader
}

// UploadScalar is the custom GraphQL scalar that represents a file upload.
// Clients send files using the multipart request specification; inputs are
// never supplied as literal values, so Serialize is a no-op and ParseValue
// simply passes through the *Upload value injected by the multipart parser.
var UploadScalar = graphql.NewScalar(graphql.ScalarConfig{
	Name:        "Upload",
	Description: "The `Upload` scalar type represents a file upload following the GraphQL multipart request specification.",
	Serialize: func(value interface{}) interface{} {
		// Uploads are input-only; serialisation isn't meaningful.
		return nil
	},
	ParseValue: func(value interface{}) interface{} {
		// The multipart parser injects an *Upload into the variable map.
		if u, ok := value.(*Upload); ok {
			return u
		}
		return nil
	},
	ParseLiteral: func(valueAST ast.Value) interface{} {
		// Upload values cannot appear as inline literals.
		return nil
	},
})

// maxUploadMemory is the maximum memory (in bytes) used for buffering
// uploaded files in memory before spilling to disk. 32 MiB default.
const maxUploadMemory int64 = 32 << 20

// DefaultUploadDir is the default directory where uploaded files are saved
// when using SaveUpload without a custom path.
const DefaultUploadDir = "./uploads"

// parseMultipartRequest implements the GraphQL multipart request spec
// (https://github.com/jaydenseric/graphql-multipart-request-spec).
//
// A conforming request is a multipart/form-data POST with at least three
// fields:
//
//  1. "operations" – a JSON string containing the GraphQL request (query,
//     variables, operationName). File placeholders inside variables are set
//     to null.
//  2. "map" – a JSON object mapping file field names to an array of object-
//     paths in the operations structure where the corresponding Upload
//     should be injected (e.g. {"0": ["variables.file"]}).
//  3. File fields – the actual file parts, keyed by the names referenced
//     in "map".
//
// On success the returned GraphqlRequest will have its Variables populated
// with *Upload values at the mapped paths.
func parseMultipartRequest(r *http.Request) (*GraphqlRequest, error) {
	// ── 1. Parse the multipart form ──────────────────────────────────────
	if err := r.ParseMultipartForm(maxUploadMemory); err != nil {
		return nil, fmt.Errorf("failed to parse multipart form: %w", err)
	}

	// ── 2. Read the "operations" field ───────────────────────────────────
	opsJSON := r.FormValue("operations")
	if opsJSON == "" {
		return nil, errors.New("missing \"operations\" field in multipart request")
	}

	var req GraphqlRequest
	if err := json.Unmarshal([]byte(opsJSON), &req); err != nil {
		return nil, fmt.Errorf("invalid \"operations\" JSON: %w", err)
	}

	// ── 3. Read the "map" field ──────────────────────────────────────────
	mapJSON := r.FormValue("map")
	if mapJSON == "" {
		// No file mappings – behave as a normal request.
		return &req, nil
	}

	var uploadMap map[string][]string
	if err := json.Unmarshal([]byte(mapJSON), &uploadMap); err != nil {
		return nil, fmt.Errorf("invalid \"map\" JSON: %w", err)
	}

	// ── 4. Inject *Upload values into the variables ──────────────────────
	if req.Variables == nil {
		req.Variables = make(map[string]interface{})
	}

	for fieldName, objectPaths := range uploadMap {
		file, header, err := r.FormFile(fieldName)
		if err != nil {
			return nil, fmt.Errorf("missing file field %q referenced in map: %w", fieldName, err)
		}

		upload := &Upload{
			File:   file,
			Header: header,
		}

		for _, objPath := range objectPaths {
			if err := setNestedValue(req.Variables, objPath, upload); err != nil {
				return nil, fmt.Errorf("failed to set upload at path %q: %w", objPath, err)
			}
		}
	}

	return &req, nil
}

// setNestedValue sets a value inside a nested map[string]interface{} or
// []interface{} structure using a dot-separated object path like
// "variables.input.file" or "variables.files.0".
//
// The first segment MUST be "variables" (as required by the spec); it is
// stripped automatically.
func setNestedValue(variables map[string]interface{}, path string, value interface{}) error {
	parts := strings.Split(path, ".")
	if len(parts) < 2 {
		return fmt.Errorf("path %q must have at least two segments (e.g. variables.file)", path)
	}

	// Strip the leading "variables" segment.
	if parts[0] != "variables" {
		return fmt.Errorf("path %q must start with \"variables\"", path)
	}
	parts = parts[1:]

	// Walk down to the parent of the target.
	var current interface{} = variables
	for i := 0; i < len(parts)-1; i++ {
		current = traverseSegment(current, parts[i])
		if current == nil {
			return fmt.Errorf("could not traverse segment %q in path %q", parts[i], path)
		}
	}

	lastKey := parts[len(parts)-1]

	switch parent := current.(type) {
	case map[string]interface{}:
		parent[lastKey] = value
	case []interface{}:
		idx, err := strconv.Atoi(lastKey)
		if err != nil {
			return fmt.Errorf("expected numeric index for array segment %q", lastKey)
		}
		if idx < 0 || idx >= len(parent) {
			return fmt.Errorf("index %d out of range (len=%d)", idx, len(parent))
		}
		parent[idx] = value
	default:
		return fmt.Errorf("unexpected parent type %T at segment %q", current, lastKey)
	}
	return nil
}

// traverseSegment descends one level into a nested structure.
func traverseSegment(current interface{}, segment string) interface{} {
	switch v := current.(type) {
	case map[string]interface{}:
		return v[segment]
	case []interface{}:
		idx, err := strconv.Atoi(segment)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil
		}
		return v[idx]
	default:
		return nil
	}
}

// isMultipartRequest returns true when the incoming request carries a
// multipart/form-data content type – the signal that the Apollo Upload
// protocol is being used.
func isMultipartRequest(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return mediaType == "multipart/form-data"
}

// CloseUploads iterates over the variables of a parsed request and closes
// any *Upload file handles. Call this (via defer) after the request has
// been fully processed.
func CloseUploads(variables map[string]interface{}) {
	for _, v := range variables {
		switch val := v.(type) {
		case *Upload:
			val.File.Close() // nolint: errcheck
		case map[string]interface{}:
			CloseUploads(val)
		case []interface{}:
			closeUploadSlice(val)
		}
	}
}

func closeUploadSlice(s []interface{}) {
	for _, v := range s {
		switch val := v.(type) {
		case *Upload:
			val.File.Close() // nolint: errcheck
		case map[string]interface{}:
			CloseUploads(val)
		case []interface{}:
			closeUploadSlice(val)
		}
	}
}

// ReadUpload is a convenience helper that fully reads an Upload's file
// content into a byte slice. It is intended for use inside resolvers.
func ReadUpload(u *Upload) ([]byte, error) {
	if u == nil || u.File == nil {
		return nil, errors.New("upload is nil")
	}
	defer u.File.Close() // nolint: errcheck
	return io.ReadAll(u.File)
}

// SaveUpload persists an uploaded file to the given directory and returns
// the full path of the saved file. If dir is empty, DefaultUploadDir is
// used. The directory is created automatically if it does not exist.
//
// The file is saved using its original filename from the multipart header.
// After saving, the multipart file handle is closed automatically.
func SaveUpload(u *Upload, dir string) (string, error) {
	if u == nil || u.File == nil {
		return "", errors.New("upload is nil")
	}

	if dir == "" {
		dir = DefaultUploadDir
	}

	// Ensure the upload directory exists.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create upload directory %q: %w", dir, err)
	}

	// Use the original filename; strip any directory components for safety.
	filename := filepath.Base(u.Header.Filename)
	if filename == "" || filename == "." || filename == string(os.PathSeparator) {
		return "", errors.New("uploaded file has no valid filename")
	}

	dstPath := filepath.Join(dir, filename)

	dst, err := os.Create(dstPath) // nolint: gosec
	if err != nil {
		return "", fmt.Errorf("failed to create file %q: %w", dstPath, err)
	}
	defer dst.Close() // nolint: errcheck

	// Rewind the source in case it was partially read before.
	if seeker, ok := u.File.(io.Seeker); ok {
		_, _ = seeker.Seek(0, io.SeekStart)
	}

	if _, err := io.Copy(dst, u.File); err != nil {
		return "", fmt.Errorf("failed to write uploaded file: %w", err)
	}

	// Close the multipart handle now that we are done.
	u.File.Close() // nolint: errcheck

	return dstPath, nil
}
