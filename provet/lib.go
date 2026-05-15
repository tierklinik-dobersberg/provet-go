//go:generate oapi-codegen --generate client,types -config ../oapi.cfg.yml -package provet -o ./provet.gen.go ../api-1.yaml

package provet

import (
	"context"
	"fmt"
	"log"
	"net/http"

	"golang.org/x/oauth2/clientcredentials"
)

func NewWithClientCredentials(ctx context.Context, provetId int, clientId string, clientSecret string) (*ClientWithResponses, error) {
	server := fmt.Sprintf("https://provetcloud.com/%d/", provetId)

	cfg := clientcredentials.Config{
		ClientID:     clientId,
		ClientSecret: clientSecret,
		TokenURL:     server + "oauth2/token/",
	}

	return NewClientWithResponses(server+"api/0.1", func(p *ProvetClient) error {
		p.Client = cfg.Client(ctx)

		p.RequestEditors = append(p.RequestEditors, func(ctx context.Context, req *http.Request) error {
			log.Println(req.URL.String())
			return nil
		})

		return nil
	})
}
