package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bufferedResponse struct {
	header        http.Header
	body          bytes.Buffer
	status, limit int
	overflow      bool
}

func newBufferedResponse(limit int) *bufferedResponse {
	return &bufferedResponse{header: make(http.Header), limit: limit}
}
func (b *bufferedResponse) Header() http.Header { return b.header }
func (b *bufferedResponse) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}
func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = 200
	}
	if b.body.Len()+len(p) > b.limit {
		b.overflow = true
		return 0, errors.New("response exceeds MCP limit")
	}
	return b.body.Write(p)
}
func (b *bufferedResponse) flush(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	status := b.status
	if status == 0 {
		status = 200
	}
	w.WriteHeader(status)
	_, _ = w.Write(b.body.Bytes())
}
func (s *Server) invokeAPI(ctx context.Context, method, path string, body any) *bufferedResponse {
	data, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	out := newBufferedResponse(5 << 20)
	s.mux.ServeHTTP(out, req)
	return out
}
func apiTool[In any](s *Server, server *mcp.Server, name, description, method string, path func(In) string, body func(In) any) {
	destructive := method == "DELETE" || name == "purge_documents" || name == "update_user"
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: method == "GET", DestructiveHint: &destructive}}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		// Recheck the current identity for every operation, including role changes during a call.
		p, ok := ctx.Value(identityKey{}).(identity)
		if !ok {
			return nil, nil, errors.New("требуется авторизация")
		}
		u, err := s.store.UserByID(ctx, p.User.ID)
		if err != nil || !u.Active {
			return nil, nil, errors.New("пользователь отключён")
		}
		ctx = context.WithValue(ctx, identityKey{}, identity{User: u, Token: true})
		var payload any
		if body != nil {
			payload = body(in)
		}
		out := s.invokeAPI(ctx, method, path(in), payload)
		if out.overflow {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Ответ слишком большой. Уменьшите limit или используйте скачивание через HTTP API."}}}, nil, nil
		}
		text := strings.TrimSpace(out.body.String())
		if text == "" {
			text = `{"status":"ok"}`
		}
		return &mcp.CallToolResult{IsError: out.status >= 400, Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
}
func fixed[T any](path string) func(T) string { return func(T) string { return path } }
func payload[T any](v T) any                  { return v }

type noArgs struct{}
type idArgs struct {
	ID int64 `json:"id" jsonschema:"ID записи"`
}
type listTenderArgs struct {
	View      string `json:"view,omitempty" jsonschema:"matches (default): monitoring matches and unverified; all: every saved result including excluded and legacy"`
	Sort      string `json:"sort,omitempty"`
	ProfileID int64  `json:"profile_id,omitempty"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Offset    int    `json:"offset,omitempty"`
}
type runsArgs struct {
	Limit int `json:"limit,omitempty"`
}
type keyArgs struct {
	Name string `json:"name"`
}
type monitorArgs struct {
	ID      int64          `json:"id"`
	Monitor MonitorRequest `json:"monitor"`
}
type toggleArgs struct {
	ID     int64 `json:"id"`
	Active bool  `json:"active"`
}
type userArgs struct {
	ID     int64  `json:"id"`
	Role   string `json:"role"`
	Active bool   `json:"active"`
}
type purgeArgs struct {
	OlderThanDays int `json:"older_than_days"`
}
type documentArgs struct {
	TenderID int64 `json:"tender_id"`
	Index    int   `json:"index"`
}
type connectionArgs struct {
	ClientID string `json:"client_id"`
}
type notificationArgs struct {
	Channel        string `json:"channel"`
	WebhookURL     string `json:"webhook_url,omitempty"`
	TelegramToken  string `json:"telegram_token,omitempty"`
	TelegramChatID string `json:"telegram_chat_id,omitempty"`
}

func (s *Server) newMCP(admin bool) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "Тендерный радар", Version: "1.0.0"}, nil)
	apiTool(s, server, "current_user", "Текущий пользователь и адрес MCP", "GET", fixed[noArgs]("/api/me"), nil)
	apiTool(s, server, "list_tenders", "Закупки с пагинацией limit и offset. deadline_msk — точный срок, msp_only=true — только МСП. Пропуск поля означает, что данных нет. document_coverage — доступность текущих вложений.", "GET", func(a listTenderArgs) string {
		return "/api/tenders?" + url.Values{"view": {a.View}, "q": {a.Query}, "sort": {a.Sort}, "profile_id": {strconv.FormatInt(a.ProfileID, 10)}, "limit": {strconv.Itoa(a.Limit)}, "offset": {strconv.Itoa(a.Offset)}}.Encode()
	}, nil)
	apiTool(s, server, "list_plan_positions", "Позиции планов по поиску и подпискам на заказчиков, до 50 за страницу.", "GET", func(a listTenderArgs) string {
		return "/api/plan-positions?" + url.Values{"q": {a.Query}, "profile_id": {strconv.FormatInt(a.ProfileID, 10)}, "offset": {strconv.Itoa(a.Offset)}}.Encode()
	}, nil)
	apiTool(s, server, "get_tender", "Карточка и документы. superseded=true означает отсутствие ссылки в последней редакции. Сохраняйте исходные индексы для read_document.", "GET", func(a idArgs) string { return fmt.Sprintf("/api/tenders/%d", a.ID) }, nil)
	apiTool(s, server, "summary", "Сводка по закупкам. future_documents — комплектность файлов для будущих дат подачи по Москве.", "GET", func(a struct {
		View      string `json:"view,omitempty"`
		ProfileID int64  `json:"profile_id,omitempty"`
		Query     string `json:"query,omitempty"`
	}) string {
		return "/api/summary?" + url.Values{"view": {a.View}, "q": {a.Query}, "profile_id": {strconv.FormatInt(a.ProfileID, 10)}}.Encode()
	}, nil)
	apiTool(s, server, "start_search", "Поставить поиск в очередь. stages: af, ca, pc, pa; depth — лимит десятков извещений на фразу.", "POST", fixed[SearchSpec]("/api/searches"), payload[SearchSpec])
	apiTool(s, server, "eis_status", "Срок токена и ход выгрузки ЕИС", "GET", fixed[noArgs]("/api/eis/status"), nil)
	apiTool(s, server, "current_job", "Текущее задание поиска", "GET", fixed[noArgs]("/api/jobs/current"), nil)
	apiTool(s, server, "list_runs", "История заданий", "GET", func(a runsArgs) string { return "/api/runs?limit=" + strconv.Itoa(a.Limit) }, nil)
	apiTool(s, server, "get_run", "Состояние конкретного задания по run_id", "GET", func(a idArgs) string { return fmt.Sprintf("/api/runs/%d", a.ID) }, nil)
	apiTool(s, server, "list_monitors", "Все мониторинги команды", "GET", fixed[noArgs]("/api/monitors"), nil)
	apiTool(s, server, "create_monitor", "Создать мониторинг. source: tenders, plans, customers. Для customers передайте ИНН в keywords. interval_minutes: 60,360,720,1440; notification_mode: digest,per_item.", "POST", fixed[MonitorRequest]("/api/monitors"), payload[MonitorRequest])
	apiTool(s, server, "update_monitor", "Изменить настройки мониторинга", "PUT", func(a monitorArgs) string { return fmt.Sprintf("/api/monitors/%d", a.ID) }, func(a monitorArgs) any { return a.Monitor })
	apiTool(s, server, "set_monitor_active", "Поставить мониторинг на паузу или возобновить", "PATCH", func(a toggleArgs) string { return fmt.Sprintf("/api/monitors/%d", a.ID) }, func(a toggleArgs) any { return map[string]bool{"active": a.Active} })
	apiTool(s, server, "delete_monitor", "Удалить мониторинг и его историю уведомлений", "DELETE", func(a idArgs) string { return fmt.Sprintf("/api/monitors/%d", a.ID) }, nil)
	apiTool(s, server, "run_monitor", "Запустить мониторинг сейчас", "POST", func(a idArgs) string { return fmt.Sprintf("/api/monitors/%d/run", a.ID) }, nil)
	apiTool(s, server, "test_notification", "Отправить тестовое уведомление webhook или Telegram", "POST", fixed[notificationArgs]("/api/notifications/test"), payload[notificationArgs])
	apiTool(s, server, "list_keys", "Список собственных API-ключей без секретов", "GET", fixed[noArgs]("/api/keys"), nil)
	apiTool(s, server, "create_key", "Создать собственный API/MCP-ключ. Секрет возвращается только один раз.", "POST", fixed[keyArgs]("/api/keys"), payload[keyArgs])
	apiTool(s, server, "revoke_key", "Отозвать собственный API/MCP-ключ", "DELETE", func(a idArgs) string { return fmt.Sprintf("/api/keys/%d", a.ID) }, nil)
	apiTool(s, server, "list_connections", "Собственные OAuth-подключения", "GET", fixed[noArgs]("/api/oauth/connections"), nil)
	apiTool(s, server, "disconnect_oauth", "Отозвать собственное OAuth-подключение", "DELETE", func(a connectionArgs) string { return "/api/oauth/connections/" + url.PathEscape(a.ClientID) }, nil)
	apiTool(s, server, "prepare_documents", "Получить или повторно загрузить все документы закупки в фоновой очереди; статус доступен в get_tender", "POST", func(a idArgs) string { return fmt.Sprintf("/api/tenders/%d/documents/refresh", a.ID) }, nil)
	s.addMCPDocuments(server)
	if admin {
		apiTool(s, server, "prepare_all_documents", "Поставить документы всех сохранённых закупок в фоновую очередь", "POST", fixed[noArgs]("/api/documents/prepare"), nil)
		apiTool(s, server, "list_users", "Список пользователей (администратор)", "GET", fixed[noArgs]("/api/users"), nil)
		apiTool(s, server, "update_user", "Роль admin/member и включение доступа. Отключение отзывает все токены пользователя.", "PATCH", func(a userArgs) string { return fmt.Sprintf("/api/users/%d", a.ID) }, func(a userArgs) any { return map[string]any{"role": a.Role, "active": a.Active} })
		apiTool(s, server, "list_invitations", "Список приглашений", "GET", fixed[noArgs]("/api/invitations"), nil)
		apiTool(s, server, "create_invitation", "Создать одноразовую ссылку на 7 дней; ссылку передать получателю самостоятельно", "POST", fixed[noArgs]("/api/invitations"), nil)
		apiTool(s, server, "revoke_invitation", "Отозвать приглашение", "DELETE", func(a idArgs) string { return fmt.Sprintf("/api/invitations/%d", a.ID) }, nil)
		apiTool(s, server, "purge_documents", "Безвозвратно удалить старые документы локально и в S3", "POST", fixed[purgeArgs]("/api/documents/purge"), payload[purgeArgs])
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: s.log})
}
func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.publicURL(r) {
		http.Error(w, "Invalid origin", 403)
		return
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		s.mcpUnauthorized(w, r)
		return
	}
	p, ok := s.bearerIdentity(r, parts[1])
	if !ok {
		s.mcpUnauthorized(w, r)
		return
	}
	r = withIdentity(r, p.User, true)
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if p.User.Role == "admin" {
		s.mcpAdmin.ServeHTTP(w, r)
	} else {
		s.mcpMember.ServeHTTP(w, r)
	}
}
func (s *Server) mcpUnauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.publicURL(r)+`/.well-known/oauth-protected-resource/mcp", scope="mcp"`)
	oauthError(w, 401, "invalid_token", "A valid Bearer token is required")
}
