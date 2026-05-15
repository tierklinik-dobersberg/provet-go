# provet-go

A golang library for interacting with the REST API of Provet Cloud.
The client itself is generated using oapi-codegen on hte api-1.yaml file.
Note the the OpenAPI Spec from Provet does contain a few issues so the file has been manually fixed and a patch for found problems has been submitted to Provet.

Current API Version: [Provet Rest API v0.1](https://developers.provetcloud.com/restapi/0.1/)


**Note:** This project is not associated with Provet-Cloud in anyway. Please report any issues here.


## Usage

### Generating code

First download the latest OpenAPI Spec in YAML format from [here](https://developers.provetcloud.com/resteapi/0.1/) and save it as api-1-original.yml.
Also make sure you have [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) installed and in your `$PATH`.

If you want to try code generation on the original file or apply custom fixes, rename it to `api-1.yaml`.

If you want to use the fixes and patches available in this repo, run the following:

```bash
patch ./api-1-original.yaml api-1.patch -o ./api-1.yaml
```

Finally, generate the client by using the go toolchain (oapi-codegen **must** be in your PATH):

```bash
go generate ./...
```

### Commandline

This repository contains a simple binary (`cmd/provetcli`) to test out the Provet REST API.
Note that the client itself is built using reflection on the generated code by oapi-codegen.

Build the binary from source or download the pre-build binaries from Github release page.

```bash
go install github.com/tierklinik-dobersberg/provet-go/cmd/provetcli
```


```bash
# Export your provet instance ID
export PROVET_ID=1111

# Export your OAuth2 client credentials
export CLIENT_ID=xxxx
export CLIENT_SECRET=yyyy

# Use provetcli to test or interact with the API
./provetcli consultation list --zip-code-in 3843,3842 --firstname-is Musterfrau --page-size 100
```

#### RAW Mode

Since I encountered a couple of issues with the Provet API specification, you may get errors that the Provet response could not be parsed into the generated response object.
If that is the case, you can use `PROVET_RAW=1` environment variable. If set, `provetcli` does not try to parse the response into the strictly types response objects but rather directly prints the returned JSON object. Use that to find the actual response format and update api-1.yaml accordingly.

```bash
PROVET_RAW=1 ./provetcli department list
```


### Library

This repository is mainly meant to hold a library for interacting with the Provet API.

```go
package main

const ProvetId = 1111
const ClientId = "xxxx"
const ClientSecret = "yyyy"

func main() {

			cli, err := provet.NewWithClientCredentials(context.Background(), ProvetId, ClientId, ClientSecret)
			if err != nil {
				log.Fatalf("failed to create provet client: %s", err)
			}
            
            zipCodes := []string{"3843, 3842"}
            firstName := "Musterfrau"

            res, err := cli.ClientListWithResponse(
                context.Background(),
                &provet.ClientListParams{
                    ZipCodeIn: zipCodes,
                    FirstnameIs: firstName,
                },
            )
            if err != nil {
                log.Fatalf("failed to call provet api: %s", err)
            }
            
            if res.StatusCode() != 200 {
                log.Fatalf("got unexpected status code %s", res.StatusCode())
            }

            spew.Dump(res.JSON200)
}

```
