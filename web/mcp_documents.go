package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const mcpDocumentLimit = 5 << 20

func documentURI(id int64, index int) string {
	return fmt.Sprintf("tender://documents/%d/%d", id, index)
}
func (s *Server) readMCPDocument(ctx context.Context, id int64, index int) (*mcp.ResourceContents, error) {
	p, ok := ctx.Value(identityKey{}).(identity)
	if !ok {
		return nil, fmt.Errorf("требуется авторизация")
	}
	u, err := s.store.UserByID(ctx, p.User.ID)
	if err != nil || !u.Active {
		return nil, fmt.Errorf("пользователь отключён")
	}
	path := fmt.Sprintf("/api/tenders/%d/documents/%d", id, index)
	out := s.invokeAPI(ctx, http.MethodGet, path, nil)
	if out.overflow {
		return nil, fmt.Errorf("файл больше 5 МиБ; скачайте через %s%s с Authorization: Bearer <токен>", s.publicURL(nil), path)
	}
	if out.status >= 400 {
		return nil, fmt.Errorf("%s", out.body.String())
	}
	return &mcp.ResourceContents{URI: documentURI(id, index), MIMEType: out.header.Get("Content-Type"), Blob: out.body.Bytes()}, nil
}
func (s *Server) addMCPDocuments(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: "read_document", Description: "Прочитать документ закупки (до 5 МиБ); index — исходный индекс в documents, начиная с 0.", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(ctx context.Context, _ *mcp.CallToolRequest, a documentArgs) (*mcp.CallToolResult, any, error) {
		resource, err := s.readMCPDocument(ctx, a.TenderID, a.Index)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.EmbeddedResource{Resource: resource}}}, nil, nil
	})
	server.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: "tender://documents/{tender_id}/{index}", Name: "Документ закупки", Description: "Файл до 5 МиБ; идентификаторы доступны в get_tender"}, func(ctx context.Context, r *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		var id int64
		var index int
		if n, err := fmt.Sscanf(r.Params.URI, "tender://documents/%d/%d", &id, &index); err != nil || n != 2 || id <= 0 || index < 0 || r.Params.URI != documentURI(id, index) {
			return nil, fmt.Errorf("некорректный URI документа")
		}
		resource, err := s.readMCPDocument(ctx, id, index)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{resource}}, nil
	})
}
