package runtime

import (
	"errors"

	"encoding/json"
	"io"
	"net/http"

	"github.com/iancoleman/strcase"
)

type GraphqlRequest struct {
	Query         string                 `json:"query"`
	Variables     map[string]interface{} `json:"variables"`
	OperationName string                 `json:"operationName"`
}

// ParseRequest parses graphql query and variables from each request methods.
// It transparently supports the GraphQL multipart request spec (Apollo Upload)
// when the incoming Content-Type is multipart/form-data.
func parseRequest(r *http.Request) (*GraphqlRequest, error) {
	// Handle multipart/form-data (Apollo Upload) requests.
	if r.Method == http.MethodPost && isMultipartRequest(r) {
		return parseMultipartRequest(r)
	}

	var body []byte

	// Get request body
	switch r.Method {
	case http.MethodPost:
		buf, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, errors.New("malformed request body, " + err.Error())
		}
		body = buf
	case http.MethodGet:
		body = []byte(r.URL.Query().Get("query"))
	default:
		return nil, errors.New("invalid request method: '" + r.Method + "'")
	}

	// And try to parse
	var req GraphqlRequest
	if err := json.Unmarshal(body, &req); err != nil {
		// If error, the request body may come with single query line
		req.Query = string(body)
	}
	return &req, nil
}

// MarshalRequest marshals graphql request arguments to gRPC request message
func MarshalRequest(args, v interface{}, isCamel bool) error {
	if args == nil {
		return errors.New("Resolved params should be non-nil")
	}
	m, ok := args.(map[string]interface{}) // graphql.ResolveParams or nested object
	if !ok {
		return errors.New("Failed to type conversion of map[string]interface{}")
	}
	if isCamel {
		m = toLowerCaseKeys(m)
	}
	buf, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(buf, &v)
}

// Convert to lower case keyname string
func toLowerCaseKeys(args map[string]interface{}) map[string]interface{} {
	lc := make(map[string]interface{})
	for k, v := range args {
		lc[strcase.ToSnake(k)] = marshal(v)
	}
	return lc
}

// marshals interface recursively
func marshal(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		return toLowerCaseKeys(t)
	case []interface{}:
		ret := make([]interface{}, len(t))
		for i, si := range t {
			ret[i] = marshal(si)
		}
		return ret
	default:
		return t
	}
}
