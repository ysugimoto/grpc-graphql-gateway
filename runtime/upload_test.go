package runtime

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── helpers ─────────────────────────────────────────────────────────────────

// buildMultipartRequest creates an *http.Request that conforms to the
// GraphQL multipart request spec.
func buildMultipartRequest(t *testing.T, operations, mapField string, files map[string][]byte) *http.Request {
	t.Helper()

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	// "operations" field
	require.NoError(t, writer.WriteField("operations", operations))
	// "map" field
	if mapField != "" {
		require.NoError(t, writer.WriteField("map", mapField))
	}
	// file fields
	for name, content := range files {
		part, err := writer.CreateFormFile(name, name+".txt")
		require.NoError(t, err)
		_, err = part.Write(content)
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/graphql", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

// ─── isMultipartRequest ──────────────────────────────────────────────────────

func TestIsMultipartRequest_True(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/graphql", nil)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=abc123")
	assert.True(t, isMultipartRequest(req))
}

func TestIsMultipartRequest_False_JSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/graphql", nil)
	req.Header.Set("Content-Type", "application/json")
	assert.False(t, isMultipartRequest(req))
}

func TestIsMultipartRequest_False_Empty(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/graphql", nil)
	assert.False(t, isMultipartRequest(req))
}

// ─── parseMultipartRequest ───────────────────────────────────────────────────

func TestParseMultipartRequest_SingleFile(t *testing.T) {
	operations := `{"query":"mutation($file: Upload!) { upload(file: $file) { url } }","variables":{"file":null}}`
	mapField := `{"0": ["variables.file"]}`
	fileContent := []byte("hello world")

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": fileContent,
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)
	assert.Contains(t, gqlReq.Query, "mutation")

	// The "file" variable should now be an *Upload.
	raw, ok := gqlReq.Variables["file"]
	require.True(t, ok, "expected variables to contain 'file'")

	upload, ok := raw.(*Upload)
	require.True(t, ok, "expected *Upload, got %T", raw)

	data, err := io.ReadAll(upload.File)
	require.NoError(t, err)
	assert.Equal(t, fileContent, data)
	assert.Equal(t, "0.txt", upload.Header.Filename)
}

func TestParseMultipartRequest_MultipleFiles(t *testing.T) {
	operations := `{
		"query": "mutation($files: [Upload!]!) { uploads(files: $files) { url } }",
		"variables": { "files": [null, null] }
	}`
	mapField := `{"0": ["variables.files.0"], "1": ["variables.files.1"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": []byte("first file"),
		"1": []byte("second file"),
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)

	files, ok := gqlReq.Variables["files"].([]interface{})
	require.True(t, ok, "expected []interface{}, got %T", gqlReq.Variables["files"])
	require.Len(t, files, 2)

	for i, expected := range []string{"first file", "second file"} {
		u, ok := files[i].(*Upload)
		require.True(t, ok, "files[%d]: expected *Upload, got %T", i, files[i])
		data, err := io.ReadAll(u.File)
		require.NoError(t, err)
		assert.Equal(t, expected, string(data))
	}
}

func TestParseMultipartRequest_NestedPath(t *testing.T) {
	operations := `{
		"query": "mutation($input: CreatePostInput!) { createPost(input: $input) { id } }",
		"variables": { "input": { "title": "Hello", "image": null } }
	}`
	mapField := `{"0": ["variables.input.image"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": []byte("image data"),
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)

	input, ok := gqlReq.Variables["input"].(map[string]interface{})
	require.True(t, ok)

	u, ok := input["image"].(*Upload)
	require.True(t, ok, "expected *Upload at input.image, got %T", input["image"])

	data, err := io.ReadAll(u.File)
	require.NoError(t, err)
	assert.Equal(t, "image data", string(data))
}

func TestParseMultipartRequest_NoMapField(t *testing.T) {
	operations := `{"query":"{ hello }","variables":{}}`

	req := buildMultipartRequest(t, operations, "", nil)

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)
	assert.Equal(t, "{ hello }", gqlReq.Query)
}

func TestParseMultipartRequest_MissingOperations(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/graphql", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	_, err := parseMultipartRequest(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "operations")
}

func TestParseMultipartRequest_InvalidOperationsJSON(t *testing.T) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	require.NoError(t, writer.WriteField("operations", "not json"))
	require.NoError(t, writer.Close())

	req := httptest.NewRequest(http.MethodPost, "/graphql", &buf)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	_, err := parseMultipartRequest(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "operations")
}

func TestParseMultipartRequest_MissingFileField(t *testing.T) {
	operations := `{"query":"mutation($file: Upload!) { upload(file: $file) { url } }","variables":{"file":null}}`
	mapField := `{"0": ["variables.file"]}`

	// No actual file part supplied.
	req := buildMultipartRequest(t, operations, mapField, nil)

	_, err := parseMultipartRequest(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing file field")
}

// ─── setNestedValue ──────────────────────────────────────────────────────────

func TestSetNestedValue_Simple(t *testing.T) {
	vars := map[string]interface{}{"file": nil}
	err := setNestedValue(vars, "variables.file", "UPLOAD")
	require.NoError(t, err)
	assert.Equal(t, "UPLOAD", vars["file"])
}

func TestSetNestedValue_Deep(t *testing.T) {
	vars := map[string]interface{}{
		"input": map[string]interface{}{
			"avatar": nil,
		},
	}
	err := setNestedValue(vars, "variables.input.avatar", "UPLOAD")
	require.NoError(t, err)
	assert.Equal(t, "UPLOAD", vars["input"].(map[string]interface{})["avatar"])
}

func TestSetNestedValue_Array(t *testing.T) {
	vars := map[string]interface{}{
		"files": []interface{}{nil, nil, nil},
	}
	err := setNestedValue(vars, "variables.files.1", "UPLOAD")
	require.NoError(t, err)
	assert.Equal(t, "UPLOAD", vars["files"].([]interface{})[1])
}

func TestSetNestedValue_InvalidPrefix(t *testing.T) {
	vars := map[string]interface{}{}
	err := setNestedValue(vars, "nope.file", "UPLOAD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "variables")
}

func TestSetNestedValue_TooShort(t *testing.T) {
	vars := map[string]interface{}{}
	err := setNestedValue(vars, "variables", "UPLOAD")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least two segments")
}

// ─── CloseUploads ────────────────────────────────────────────────────────────

type fakeCloser struct {
	closed bool
}

func (f *fakeCloser) Read([]byte) (int, error)          { return 0, io.EOF }
func (f *fakeCloser) ReadAt([]byte, int64) (int, error) { return 0, io.EOF }
func (f *fakeCloser) Seek(int64, int) (int64, error)    { return 0, nil }
func (f *fakeCloser) Close() error                      { f.closed = true; return nil }

func TestCloseUploads_ClosesFiles(t *testing.T) {
	fc := &fakeCloser{}
	vars := map[string]interface{}{
		"file": &Upload{File: fc, Header: &multipart.FileHeader{Filename: "test.txt"}},
	}
	CloseUploads(vars)
	assert.True(t, fc.closed)
}

func TestCloseUploads_Nested(t *testing.T) {
	fc := &fakeCloser{}
	vars := map[string]interface{}{
		"input": map[string]interface{}{
			"avatar": &Upload{File: fc, Header: &multipart.FileHeader{Filename: "avatar.png"}},
		},
	}
	CloseUploads(vars)
	assert.True(t, fc.closed)
}

func TestCloseUploads_Slice(t *testing.T) {
	closers := make([]*fakeCloser, 3)
	files := make([]interface{}, 3)
	for i := range closers {
		closers[i] = &fakeCloser{}
		files[i] = &Upload{
			File:   closers[i],
			Header: &multipart.FileHeader{Filename: fmt.Sprintf("file_%d.txt", i)},
		}
	}
	vars := map[string]interface{}{
		"files": files,
	}
	CloseUploads(vars)
	for i, c := range closers {
		assert.True(t, c.closed, "closers[%d] should be closed", i)
	}
}

// ─── UploadScalar ────────────────────────────────────────────────────────────

func TestUploadScalar_ParseValue(t *testing.T) {
	u := &Upload{}
	result := UploadScalar.ParseValue(u)
	assert.Equal(t, u, result)
}

func TestUploadScalar_ParseValue_NonUpload(t *testing.T) {
	result := UploadScalar.ParseValue("not an upload")
	assert.Nil(t, result)
}

func TestUploadScalar_Serialize(t *testing.T) {
	result := UploadScalar.Serialize(&Upload{})
	assert.Nil(t, result)
}

// ─── Integration: parseRequest delegates to multipart ────────────────────────

func TestParseRequest_DelegatesToMultipart(t *testing.T) {
	operations := `{"query":"mutation($file: Upload!) { upload(file: $file) { url } }","variables":{"file":null}}`
	mapField := `{"0": ["variables.file"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": []byte("file content"),
	})

	gqlReq, err := parseRequest(req)
	require.NoError(t, err)
	assert.Contains(t, gqlReq.Query, "mutation")

	u, ok := gqlReq.Variables["file"].(*Upload)
	require.True(t, ok)

	data, err := io.ReadAll(u.File)
	require.NoError(t, err)
	assert.Equal(t, "file content", string(data))
}

// ─── ReadUpload ──────────────────────────────────────────────────────────────

func TestReadUpload_Success(t *testing.T) {
	content := []byte("file content here")
	operations := `{"query":"mutation($f: Upload!) { upload(file: $f) { ok } }","variables":{"f":null}}`
	mapField := `{"0": ["variables.f"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": content,
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)

	u := gqlReq.Variables["f"].(*Upload)
	data, err := ReadUpload(u)
	require.NoError(t, err)
	assert.Equal(t, content, data)
}

func TestReadUpload_Nil(t *testing.T) {
	_, err := ReadUpload(nil)
	require.Error(t, err)
}

// ─── SaveUpload ──────────────────────────────────────────────────────────────

func TestSaveUpload_Success(t *testing.T) {
	content := []byte("saved file content")
	operations := `{"query":"mutation($f: Upload!) { upload(file: $f) { ok } }","variables":{"f":null}}`
	mapField := `{"0": ["variables.f"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": content,
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)

	u := gqlReq.Variables["f"].(*Upload)

	// Use a temp directory so we don't pollute the project.
	dir := t.TempDir()
	savedPath, err := SaveUpload(u, dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "0.txt"), savedPath)

	// Verify the file was actually written to disk.
	data, err := os.ReadFile(savedPath)
	require.NoError(t, err)
	assert.Equal(t, content, data)
}

func TestSaveUpload_DefaultDir(t *testing.T) {
	content := []byte("default dir test")
	operations := `{"query":"mutation($f: Upload!) { upload(file: $f) { ok } }","variables":{"f":null}}`
	mapField := `{"0": ["variables.f"]}`

	req := buildMultipartRequest(t, operations, mapField, map[string][]byte{
		"0": content,
	})

	gqlReq, err := parseMultipartRequest(req)
	require.NoError(t, err)

	u := gqlReq.Variables["f"].(*Upload)

	// Pass empty string to trigger the DefaultUploadDir fallback.
	savedPath, err := SaveUpload(u, "")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(DefaultUploadDir, "0.txt"), savedPath)

	// Clean up.
	_ = os.Remove(savedPath)
	_ = os.Remove(DefaultUploadDir)
}

func TestSaveUpload_Nil(t *testing.T) {
	_, err := SaveUpload(nil, t.TempDir())
	require.Error(t, err)
}
