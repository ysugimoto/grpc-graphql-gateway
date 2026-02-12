package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/graphql-go/graphql"
	"github.com/ysugimoto/grpc-graphql-gateway/example/greeter/greeter"
	"github.com/ysugimoto/grpc-graphql-gateway/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// ── Apollo Upload handler ────────────────────────────────────────────────────
// This handler wraps the auto-generated Greeter handler and overrides
// GetMutations to expose the "uploadFile" mutation using the Upload scalar.
// When a client sends a multipart request following the Apollo Upload spec,
// the runtime automatically injects a *runtime.Upload into the variables.

type uploadAwareHandler struct {
	host string
}

func (h *uploadAwareHandler) CreateConnection(ctx context.Context) (*grpc.ClientConn, func(), error) {
	conn, err := grpc.NewClient(h.host, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, nil, err
	}
	return conn, func() { conn.Close() }, nil
}

// GetQueries delegates to the auto-generated handler.
func (h *uploadAwareHandler) GetQueries(conn *grpc.ClientConn) graphql.Fields {
	resolver := greeter.Gql__type_HelloReply() // ensure types are initialized
	_ = resolver
	return graphql.Fields{
		"hello": &graphql.Field{
			Type: greeter.Gql__type_HelloReply(),
			Args: graphql.FieldConfigArgument{
				"name": &graphql.ArgumentConfig{
					Type: graphql.NewNonNull(graphql.String),
				},
			},
			Resolve: func(p graphql.ResolveParams) (interface{}, error) {
				var req greeter.HelloRequest
				if err := runtime.MarshalRequest(p.Args, &req, false); err != nil {
					return nil, fmt.Errorf("failed to marshal request for hello: %w", err)
				}
				client := greeter.NewGreeterClient(conn)
				resp, err := client.SayHello(p.Context, &req)
				if err != nil {
					return nil, fmt.Errorf("failed to call RPC SayHello: %w", err)
				}
				return runtime.MarshalResponse(resp), nil
			},
		},
		"goodbye": &graphql.Field{
			Type: greeter.Gql__type_GoodbyeReply(),
			Args: graphql.FieldConfigArgument{
				"name": &graphql.ArgumentConfig{
					Type: graphql.NewNonNull(graphql.String),
				},
			},
			Resolve: func(p graphql.ResolveParams) (interface{}, error) {
				var req greeter.GoodbyeRequest
				if err := runtime.MarshalRequest(p.Args, &req, false); err != nil {
					return nil, fmt.Errorf("failed to marshal request for goodbye: %w", err)
				}
				client := greeter.NewGreeterClient(conn)
				resp, err := client.SayGoodbye(p.Context, &req)
				if err != nil {
					return nil, fmt.Errorf("failed to call RPC SayGoodbye: %w", err)
				}
				return runtime.MarshalResponse(resp), nil
			},
		},
	}
}

// GetMutations exposes the "uploadFile" mutation with the Upload scalar.
func (h *uploadAwareHandler) GetMutations(conn *grpc.ClientConn) graphql.Fields {
	return graphql.Fields{
		"uploadFile": &graphql.Field{
			Type:        greeter.Gql__type_UploadFileResponse(),
			Description: "Upload a file via Apollo Upload (multipart/form-data)",
			Args: graphql.FieldConfigArgument{
				"file": &graphql.ArgumentConfig{
					Type:        graphql.NewNonNull(runtime.UploadScalar),
					Description: "The file to upload (sent via multipart form-data)",
				},
			},
			Resolve: func(p graphql.ResolveParams) (interface{}, error) {
				// The runtime multipart parser injects *runtime.Upload here.
				upload, ok := p.Args["file"].(*runtime.Upload)
				if !ok {
					return nil, fmt.Errorf("expected *runtime.Upload for 'file', got %T", p.Args["file"])
				}

				// Save the uploaded file to the ./uploads directory.
				savedPath, err := runtime.SaveUpload(upload, runtime.DefaultUploadDir)
				if err != nil {
					return nil, fmt.Errorf("failed to save uploaded file: %w", err)
				}
				log.Printf("File saved to: %s", savedPath)

				// Read the saved file so we can still forward bytes to gRPC.
				data, err := os.ReadFile(savedPath)
				if err != nil {
					return nil, fmt.Errorf("failed to read saved file: %w", err)
				}

				// Build the gRPC request and forward to the backend.
				client := greeter.NewGreeterClient(conn)
				resp, err := client.UploadFile(p.Context, &greeter.UploadFileRequest{
					Filename:    upload.Header.Filename,
					ContentType: upload.Header.Header.Get("Content-Type"),
					Content:     data,
				})
				if err != nil {
					return nil, fmt.Errorf("failed to call RPC UploadFile: %w", err)
				}

				return runtime.MarshalResponse(resp), nil
			},
		},
	}
}

func (h *uploadAwareHandler) GetSubscriptions(conn *grpc.ClientConn) graphql.Fields {
	return graphql.Fields{}
}

func main() {
	mux := runtime.NewServeMux()

	// Register the upload-aware handler with queries + upload mutation.
	if err := mux.AddHandler(&uploadAwareHandler{host: "localhost:50051"}); err != nil {
		log.Fatalln(err)
	}

	http.Handle("/graphql", mux)
	log.Println("GraphQL gateway with Apollo Upload listening on :8888")
	log.Println("")
	log.Println("Try uploading a file:")
	log.Println(`  curl http://localhost:8888/graphql \`)
	log.Println(`    -F operations='{"query":"mutation($file: Upload!) { uploadFile(file: $file) { filename size message } }","variables":{"file":null}}' \`)
	log.Println(`    -F map='{"0":["variables.file"]}' \`)
	log.Println(`    -F 0=@yourfile.txt`)
	log.Fatalln(http.ListenAndServe(":8888", nil))
}
