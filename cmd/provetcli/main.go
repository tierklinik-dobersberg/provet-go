package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mitchellh/mapstructure"
	"github.com/oapi-codegen/runtime/types"
	"github.com/spf13/cobra"
	"github.com/tierklinik-dobersberg/provet-go/provet"
)

var cli = new(provet.ClientWithResponses)

func main() {
	var (
		provetId     int
		clientId     string
		clientSecret string
	)

	cmd := &cobra.Command{
		Use: "provetcli",
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {

			wrapped, err := provet.NewWithClientCredentials(cmd.Context(), provetId, clientId, clientSecret)
			if err != nil {
				return fmt.Errorf("failed to create provet client: %w", err)
			}

			cli.ClientInterface = wrapped.ClientInterface

			return nil
		},
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("Use --help for a list of subcommands")
			os.Exit(1)
		},
	}

	// If there's a PROVET_ID env var, parse it as a string and use it as a default
	// for --provet-id
	if v := os.Getenv("PROVET_ID"); v != "" {
		if id, err := strconv.Atoi(v); err == nil {
			provetId = int(id)
		} else {
			log.Fatalf("invalid PROVET_ID env variable: %s", err)
		}
	}

	// Setup persistant flags for client creation
	f := cmd.PersistentFlags()
	{
		f.IntVar(&provetId, "provet-id", provetId, "The ID of the Provet deployment")
		f.StringVar(&clientId, "client-id", os.Getenv("CLIENT_ID"), "The oauth2 client ID")
		f.StringVar(&clientSecret, "client-secret", os.Getenv("CLIENT_SECRET"), "The oauth2 client secret")
	}

	// Add subcommands
	if err := inspectAndCreateCommands(cmd, cli); err != nil {
		log.Fatalf("failed to create sub-commands: %s", err)
	}

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		log.Fatal(err.Error())
	}
}

// WithStatusCode is implemented by all Response-types of oapi-codegen
type WithStatusCode interface {
	StatusCode() int
}

func inspectAndCreateCommands(root *cobra.Command, cli any) error {
	cV := reflect.ValueOf(cli)

	rawCall := os.Getenv("PROVET_RAW") == "1"

	for m := range cV.Methods() {
		if rawCall && strings.HasSuffix(m.Name, "WithResponse") {
			continue
		}

		if !rawCall && !strings.HasSuffix(m.Name, "WithResponse") {
			continue
		}

		if strings.Contains(m.Name, "WithFormdataBody") || strings.Contains(m.Name, "WithBody") {
			continue
		}

		name := strings.TrimSuffix(m.Name, "WithResponse")
		parts := splitOnUppercase(name)

		// the first part is the resource scope
		scope := parts[0]
		parts = parts[1:]

		cmd := findOrCreateSubcommand(root, []string{scope, strings.Join(parts, "-")})

		createCommand(cmd, cV, m, rawCall)
	}

	return nil
}

func findSubCommand(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Use == name {
			return c
		}
	}

	return nil
}

func findOrCreateSubcommand(parent *cobra.Command, parts []string) *cobra.Command {
	iter := parent

	for _, p := range parts {
		sub := findSubCommand(iter, p)
		if sub == nil {
			sub = &cobra.Command{
				Use: p,
				Run: func(cmd *cobra.Command, args []string) {
					log.Println("use --help for a list of subcommands")
				},
			}

			iter.AddCommand(sub)
		}

		iter = sub
	}

	return iter
}

// createCommand uses refelction on the passed method to create positional arguments and flags on
// the passed cobra.Command.
// It finally sets cmd.Run to be able to call the passed method and print the result.
func createCommand(cmd *cobra.Command, cli reflect.Value, method reflect.Method, rawCall bool) {
	// methodArgGenerators are used to actually prepare the reflect.Value parameters
	// for the method call.
	var methodArgsGenerators []func(cmd *cobra.Command, args []string) (reflect.Value, error)

	// Tracks the number of positional arguments (OAS path parameters) for the command
	// so we can add that to cobra's help page.
	var staticArgs int

	// range over all input parameters and create methodArgGenerators for them
	for i := range method.Type.NumIn() {
		// skip the first two arguments since the method signature of oapi-codegen
		// methods always include the client receiver and a context
		if i <= 1 { // self, context.Context
			continue
		}

		// skip the last argument as it's the variadic requestEditorFns
		if i == method.Type.NumIn()-1 {
			continue
		}

		// acutually get the parameter type
		param := method.Type.In(i)

		switch param.Kind() {

		// positional string parameter
		case reflect.String:
			methodArgsGenerators = append(methodArgsGenerators, func(cmd *cobra.Command, args []string) (reflect.Value, error) {
				return reflect.ValueOf(args[i-2]), nil
			})
			staticArgs++

		// positional int parameter
		case reflect.Int:
			methodArgsGenerators = append(methodArgsGenerators, func(cmd *cobra.Command, args []string) (reflect.Value, error) {
				num, err := strconv.Atoi(args[i-2])
				if err != nil {
					return reflect.Value{}, err
				}
				return reflect.ValueOf(num), nil
			})
			staticArgs++

		// OAS only supports string or integer parameters in paths (actually double and boolean but rare)
		// oapi-codegen uses type suffices like Params (query-parameters) and Request (request body)
		// for the struct type so we use them to decide what to do.
		default:
			p := param

			// we need the actual types now so get rid of any pointer
			if p.Kind() == reflect.Ptr {
				p = p.Elem()
			}

			switch {
			// query parameter struct
			case strings.HasSuffix(p.Name(), "Params"):
				paramParser, err := generateStructFlagParser(cmd, "", param)
				if err != nil {
					log.Fatalf("failed to generate parameter parser for parameter %d (%s) in %s: %s", i, param.Name(), method.Name, err)
				}

				methodArgsGenerators = append(methodArgsGenerators, paramParser)

			// body struct
			case strings.HasSuffix(p.Name(), "JSONRequestBody") || strings.HasSuffix(p.Name(), "Request"):
				cmd.Short = fmt.Sprintf("Request payload of type %s is read from stdin", param.Name())

				methodArgsGenerators = append(methodArgsGenerators, func(cmd *cobra.Command, args []string) (reflect.Value, error) {
					body := reflect.New(param)

					decoder := json.NewDecoder(os.Stdin)

					if err := decoder.Decode(body.Interface()); err != nil {
						return reflect.Value{}, fmt.Errorf("failed to read body")
					}

					return body.Elem(), nil
				})

				// anything else is not yet supported
			default:
				log.Fatalf("unsupported type %s (%s) of parameter %d in %s", param.Name(), param.Kind().String(), i, method.Name)
			}
		}
	}

	// set the number of expected positional (path) parameters
	cmd.Args = cobra.ExactArgs(staticArgs)

	// create the actual execution function for the cli cmd
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// prepare the method parameters using our methodArgsgenerators
		var callArgs []reflect.Value
		for _, m := range methodArgsGenerators {
			arg, err := m(cmd, args)
			if err != nil {
				log.Fatalf("failed to perpare argument for execution: %s", err)
			}

			callArgs = append(callArgs, arg)
		}

		// actually call the reflected method
		// using {cli, context, ...callArgs}
		out := method.Func.Call(append([]reflect.Value{
			cli,
			reflect.ValueOf(cmd.Context()),
		}, callArgs...))

		// oapi-codegen method always return two values with the second one
		// being error. Let's check that first
		if err, ok := out[1].Interface().(error); ok && err != nil {
			log.Fatalf("failed to call method: %s", err.Error())
		}

		// both, the WithResponse methods and the ones without the prefix return
		// a struct (either XXXResponse or *http.Response) which satisfy the
		// WithStatusCode interface. So let's check the http response status
		// next.
		if statusCoder, ok := out[0].Interface().(WithStatusCode); ok {
			if statusCoder.StatusCode() < 200 || statusCoder.StatusCode() >= 300 {
				log.Fatalf("got unexpected status code %d", statusCoder.StatusCode())
			}
		}

		// Depending on the PROVET_RAW, we either use the plain *http.Response method
		// or the strictly typed version.
		if rawCall {
			if r, ok := out[0].Interface().(*http.Response); ok {
				// for *http.Response, read the request body, parse it into a map
				// and serialize it back as JSON using indention for better readiny.
				defer r.Body.Close()

				content, err := io.ReadAll(r.Body)
				if err != nil {
					log.Fatalf("failed to read response body: %s", err)
				}

				var m any
				if err := json.Unmarshal(content, &m); err != nil {
					log.Fatalf("failed to parse response body: %s", err)
				}

				blob, err := json.MarshalIndent(m, "", "  ")
				if err != nil {
					log.Fatalf("failed to marshal response: %s", err)
				}

				os.Stdout.Write(blob)
			} else {
				log.Fatalf("failed to get response object: %T", out[0].Interface())
			}
		} else {
			// all structs returned by the WithResponse object normally contain a JSON200
			// struct field that holds the actual, strictly typed response object.
			blob, err := json.MarshalIndent(out[0].Elem().FieldByName("JSON200").Interface(), "", "  ")
			if err != nil {
				log.Fatalf("failed to marshal response: %s", err)
			}

			os.Stdout.Write(blob)
		}

		return nil
	}
}

// generateStructFlagParser creates command line flags for paramsType and returns a method argument generator
// that poplulates a new value of paramsType and returns it for use in reflect.Method.Func.Call.
func generateStructFlagParser(cmd *cobra.Command, prefix string, paramsType reflect.Type) (func(cmd *cobra.Command, args []string) (reflect.Value, error), error) {
	// a map of flag values (flagName to their actual reflected type, i.e. *string, *int, *[]string ...)
	flagValues := make(map[string]any)
	// a map of flagNames to field's JSON name (either the field name or the json struct tag)
	flagJsonMap := make(map[string]string)

	flags := cmd.Flags()

	// we need to work on the actual parameter type and not a pointer to it
	direct := paramsType
	if paramsType.Kind() == reflect.Ptr {
		direct = paramsType.Elem()
	}

	// range of all struct fields and create the command line flags
	for sf := range direct.Fields() {
		parts := splitOnUppercase(sf.Name)
		flagName := prefix + strings.Join(parts, "-")
		optional := false

		// if the struct field type is a pointer, the query parameter is marked as
		// optional.
		ft := sf.Type
		if sf.Type.Kind() == reflect.Ptr {
			optional = true
			ft = sf.Type.Elem()
		}

		// get the JSON field name
		jsonFieldName := ft.Name()
		if jsonTag := sf.Tag.Get("json"); jsonTag != "" {
			tagParts := strings.Split(jsonTag, ",")

			if tagParts[0] != "-" {
				jsonFieldName = tagParts[0]
			}
		}

		// register the flag at cmd based on the detected type.
		// we are using Kind() here so enums (type Foo string) as actually handled
		// as their underlying type (i.e. string)
		switch ft.Kind() {

		case reflect.String:
			flagValues[jsonFieldName] = flags.String(flagName, "", "")

		case reflect.Int, reflect.Int16, reflect.Int32:
			flagValues[jsonFieldName] = flags.Int(flagName, 0, "")

		case reflect.Bool:
			flagValues[jsonFieldName] = flags.Bool(flagName, false, "")

		case reflect.Float32, reflect.Float64:
			flagValues[jsonFieldName] = flags.Float64(flagName, 0, "")

		case reflect.Slice:
			// check the slice type, we only support string and numbers for now
			switch ft.Elem().Kind() {
			case reflect.String:
				flagValues[jsonFieldName] = flags.StringSlice(flagName, nil, "")

			case reflect.Int, reflect.Int16, reflect.Int32:
				flagValues[jsonFieldName] = flags.IntSlice(flagName, nil, "")

			case reflect.Float32, reflect.Float64:
				flagValues[jsonFieldName] = flags.Float64Slice(flagName, nil, "")

			default:
				return nil, fmt.Errorf("unsupported slice type %s in %s", ft.Name, paramsType.Name())
			}

		default:
			// we skip map parameters for now as I don't know yet how to best handle them
			if ft.Kind() == reflect.Map {
				continue
			}

			// handle a few well-known types
			switch {

			// types.Date from oapi-codegen
			case ft.PkgPath() == "github.com/oapi-codegen/runtime/types" && ft.Name() == "Date":
				flagValues[jsonFieldName] = flags.Time(flagName, time.Time{}, []string{types.DateFormat}, "")

			// time.Time, always parsed as FRC3339 in provet api
			case ft.PkgPath() == "time" && ft.Name() == "Time":
				flagValues[jsonFieldName] = flags.Time(flagName, time.Time{}, []string{time.RFC3339}, "")

			// if there's a nested struct field, generate a flag parser with a new flag prefix
			// for it.
			case ft.Kind() == reflect.Struct:
				nextPrefix := strings.TrimPrefix("-", prefix+"-"+flagName)
				parser, err := generateStructFlagParser(cmd, nextPrefix, ft)
				if err != nil {
					return nil, fmt.Errorf("failed to create child parser for %s", flagName)
				}

				// when evaluating, any parser generator stored in the flagValues will be executed as
				// well
				flagValues[jsonFieldName] = parser

			default:
				return nil, fmt.Errorf("unsupported struct field type %s in %s (%v)", ft.PkgPath(), paramsType.Name(), ft)
			}
		}

		// if the flag isn't optional, mark ist as required.
		if !optional {
			if err := cmd.MarkFlagRequired(flagName); err != nil {
				return nil, fmt.Errorf("failed to mark flag as required: %s", err.Error())
			}
		}

		// keep track of jsonFieldName to flagName mapping.
		// we need that to check if the user actually specified the flag on the command line.
		// so we can distinguish between "not set" or "set to default"
		flagJsonMap[jsonFieldName] = flagName
	}

	// create the actual method argument generator
	return func(cmd *cobra.Command, args []string) (reflect.Value, error) {
		// construct a new element o the struct
		// req is now a pointer to the struct type (i.e. *XXXParams)
		req := reflect.New(paramsType.Elem())

		// range of all flagValues, execute any nested method arg generator and delete
		// all entries for flags that have not been specified on the commandline
		for jsonName, flagValue := range flagValues {
			flagName := flagJsonMap[jsonName]

			// recursivly evaluate child-structs
			if fn, ok := flagValue.(func(*cobra.Command, []string) (reflect.Value, error)); ok {
				val, err := fn(cmd, args)
				if err != nil {
					return val, err
				}

				flagValues[jsonName] = val.Interface()
			} else if flag := cmd.Flag(flagName); flag != nil && !flag.Changed {
				delete(flagValues, jsonName)
			} else if flag == nil {
				return reflect.Value{}, fmt.Errorf("failed to find flag %s for json field %s", flagName, jsonName)
			}
		}

		// I'm lazy to implement the whole type coercing and converting myself
		// so let the beautiful mapstructure lib handle that for us.
		decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
			WeaklyTypedInput: true,
			TagName:          "json",
			Result:           req.Interface(),
		})
		if err != nil {
			log.Fatalf("failed to setup request body decoder: %s", err)
		}
		if err := decoder.Decode(flagValues); err != nil {
			return reflect.Value{}, fmt.Errorf("failed to prepare request parameters: %v", err)
		}

		return req, nil
	}, nil
}

// splits a CamelCase method or type name on each cache change (i.e. from low to Upper case).
// i.e. CamelCaseWord becomes []string{"camel", "case", "word"}
func splitOnUppercase(name string) []string {
	var words []string
	l := 0
	for s := name; s != ""; s = s[l:] {
		l = strings.IndexFunc(s[1:], unicode.IsUpper) + 1
		if l <= 0 {
			l = len(s)
		}
		words = append(words, strings.ToLower(s[:l]))
	}

	return words
}
