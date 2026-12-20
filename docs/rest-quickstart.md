# REST quickstart

This guide creates a Box directly from an OCI image and runs a command in it. For complete request and response schemas, see [`api/openapi.yaml`](../api/openapi.yaml). Terms are defined in [concepts](concepts.md).

## Connect to the service

Forward the API Service to your machine. Replace the context and namespace with those of your deployment (see [deployment](deployment.md)):

```sh
kubectl --context <context> -n <namespace> port-forward --address 127.0.0.1 svc/cellbox-api 18092:8090
```

In another terminal, set the API address:

```sh
export CELLBOX_API_URL=http://127.0.0.1:18092
```

The Cellbox API does not authenticate clients. Send `Authorization: Bearer ...` only if a gateway in front of the API requires it; the gateway validates it. The `X-Cellbox-Client-ID` header selects the client data namespace and is not an authentication credential. If you omit it, the server's default namespace is used.

## Create a Box and run a command

Submit an OCI image and a caller-chosen `ownerKey`. Cellbox resolves the image reference to an immutable digest. Omit `profileId` to use the server default. Use the same client namespace throughout the example.

```sh
export CELLBOX_CLIENT_ID=local  # Replace with your deployment's namespace.
curl --fail-with-body -sS -X POST "$CELLBOX_API_URL/v1/boxes" \
  -H "X-Cellbox-Client-ID: $CELLBOX_CLIENT_ID" \
  -H 'Content-Type: application/json' \
  -d '{"image":"docker.io/library/alpine:3.22","ownerKey":"job-42"}'
```

Save the returned operation `id` and `targetId`. Poll `GET /v1/operations/{id}?waitMs=10000` until the status is `succeeded` or `failed`. Then use `GET /v1/boxes/{targetId}` to read its ID, generation and resolved image. After a transport failure, use the operation ID or locate the existing Box by your owner key before submitting another create request.

To run a time-limited shell command, pass `/bin/sh -c` explicitly. First save the Box ID and generation from the create result:

```sh
export BOX_ID='<box id>'
export BOX_GENERATION='<generation>'

curl --fail-with-body -sS -X POST "$CELLBOX_API_URL/v1/boxes/$BOX_ID/execs" \
  -H "X-Cellbox-Client-ID: $CELLBOX_CLIENT_ID" \
  -H 'Content-Type: application/json' \
  -d "{\"argv\":[\"/bin/sh\",\"-c\",\"id && pwd\"],\"timeoutMs\":30000,\"expectedGeneration\":$BOX_GENERATION}"
```

The response contains an Operation ID and `result.execId`. Poll the Operation until it ends, then GET `/v1/execs/{execId}` to read the final `stdout`, `stderr` and `exitCode`. The default timeout is 30 seconds and the maximum is 5 minutes. Output is returned once, after the command ends; PTY, stdin and streaming output are not supported. Every submission runs a new command. After a timeout, check the Operation and the Exec record before you send the command again.

When the test is done, destroy the Box explicitly, using the generation from the create result:

```sh
curl --fail-with-body -sS -X POST "$CELLBOX_API_URL/v1/boxes/$BOX_ID:destroy" \
  -H "X-Cellbox-Client-ID: $CELLBOX_CLIENT_ID" \
  -H 'Content-Type: application/json' \
  -d "{\"expectedGeneration\":$BOX_GENERATION}"
```

The request returns HTTP 202 and an Operation; poll its ID until it reaches a final state. If the client stops waiting, the accepted destroy is not cancelled.

Box destruction retains its HOME volume. If the volume is disposable, get its ID from the Box and delete it explicitly with `DELETE /v1/volumes/{id}`, then wait for the returned operation.

## Archive and restore

Archiving accepts only a suspended or failed Kubernetes Box that uses a persistent HOME. It needs archive support on the node and S3-compatible object storage. Without object storage, capture, download, restore and delete return `UNSUPPORTED_CAPABILITY`. Cellbox does not suspend or resume the source Box for you. Submit `POST /v1/boxes/{id}/archives` and wait for the Operation; a successful result gives the `archiveId`. Use `GET /v1/archives/{id}` for metadata, `GET /v1/archives/{id}/content` to download the archive and `DELETE /v1/archives/{id}` to delete it.

To restore, call `POST /v1/boxes:restore` with `archiveId` and `ownerKey`, optionally overriding the archived image with `image`. The service creates a new staged Box. After the restore Operation succeeds, your application writes any credentials it needs and then calls `POST /v1/boxes/{id}:activate` to start the workload. A candidate Box whose restore failed is not retried automatically; destroy it explicitly. The Docker provider does not support archive, restore or staged activation.
