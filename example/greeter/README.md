# Greeter example

Most simplest way to try this project example — now with **Apollo Upload** support!

## How to try

Build protoc to Go code, and start service and gateway:

```shell
make
go run service/main.go
go run gateway/main.go
```

Then services are listening:

- service - `localhost:50051`
- gateway - `localhost:8888`

## Query examples

### Hello query

```shell
curl -g "http://localhost:8888/graphql" -d '
{
  hello(name: "GraphQL Gateway") {
    message
  }
}'
```

### Upload a file (Apollo Upload)

The gateway supports file uploads via the [GraphQL multipart request spec](https://github.com/jaydenseric/graphql-multipart-request-spec) (Apollo Upload).

```shell
curl http://localhost:8888/graphql \
  -F operations='{"query":"mutation($file: Upload!) { uploadFile(file: $file) { filename contentType size message } }","variables":{"file":null}}' \
  -F map='{"0":["variables.file"]}' \
  -F 0=@README.md
```

Response:

```json
{
  "data": {
    "uploadFile": {
      "filename": "README.md",
      "contentType": "application/octet-stream",
      "size": 1234,
      "message": "Successfully uploaded README.md (1234 bytes)"
    }
  }
}
```

### How it works

1. The client sends a `multipart/form-data` POST with three fields:
   - `operations` — the GraphQL query with `null` placeholders for file variables
   - `map` — maps file field names to variable paths (e.g. `{"0": ["variables.file"]}`)
   - File fields — the actual files (e.g. `0=@myfile.txt`)

2. The gateway runtime detects the multipart content type and parses it, injecting `*runtime.Upload` values into the GraphQL variables.

3. The resolver receives the `*runtime.Upload`, reads the file bytes, and forwards them to the gRPC `UploadFile` RPC.

### Subscription example

```shell
wscat -c ws://localhost:8888/graphql -s graphql-ws
{"id":"1","type":"subscribe","payload":{"query":"subscription($name:String!){ streamHello(name:$name){ message }}","variables":{"name":"World"}}}
```
