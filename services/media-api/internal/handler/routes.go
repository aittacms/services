package handler

import (
	"net/http"

	apikitcors "github.com/aittacms/apikit/cors"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/go-zero/rest/router"

	"github.com/aittacms/services/services/media-api/internal/localstore"
	"github.com/aittacms/services/services/media-api/internal/svc"
)

type corsRouter struct {
	httpx.Router
	mw func(http.Handler) http.Handler
}

func (c corsRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mw(c.Router).ServeHTTP(w, r)
}

// NewCORSRouter wraps go-zero's default router with CORS middleware so preflight
// OPTIONS requests and unmatched static localstore paths are handled consistently.
func NewCORSRouter(cfg apikitcors.Config) httpx.Router {
	return corsRouter{
		Router: router.NewRouter(),
		mw:     apikitcors.NewMiddleware(cfg),
	}
}

func RegisterHandlers(server *rest.Server, serverCtx *svc.ServiceContext) {
	server.AddRoutes(
		[]rest.Route{
			{Method: http.MethodGet, Path: "/v1/media/healthz", Handler: HealthHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/readyz", Handler: ReadyHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/openapi.json", Handler: OpenAPIHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/swagger/", Handler: SwaggerHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/metrics", Handler: MetricsHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/capabilities", Handler: CapabilitiesHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/mcp", Handler: MCPHandler(serverCtx)},

			{Method: http.MethodPost, Path: "/v1/media/uploads", Handler: CreateUploadsHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/uploads/:uploadId/parts", Handler: SignUploadPartsHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/uploads/:uploadId/complete", Handler: CompleteUploadsHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/uploads/:uploadId", Handler: GetUploadHandler(serverCtx)},
			{Method: http.MethodDelete, Path: "/v1/media/uploads/:uploadId", Handler: AbortUploadHandler(serverCtx)},

			{Method: http.MethodGet, Path: "/v1/media/assets", Handler: ListAssetsHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/assets/:assetId", Handler: GetAssetHandler(serverCtx)},
			{Method: http.MethodPatch, Path: "/v1/media/assets/:assetId", Handler: UpdateAssetHandler(serverCtx)},
			{Method: http.MethodDelete, Path: "/v1/media/assets/:assetId", Handler: DeleteAssetHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/assets/:assetId/signed-url", Handler: CreateSignedURLHandler(serverCtx)},

			{Method: http.MethodGet, Path: "/v1/media/folders", Handler: ListFoldersHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/folders", Handler: CreateFolderHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/folders/tree", Handler: GetFolderTreeHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/folders/:folderId", Handler: GetFolderHandler(serverCtx)},
			{Method: http.MethodPatch, Path: "/v1/media/folders/:folderId", Handler: UpdateFolderHandler(serverCtx)},
			{Method: http.MethodDelete, Path: "/v1/media/folders/:folderId", Handler: DeleteFolderHandler(serverCtx)},

			{Method: http.MethodGet, Path: "/v1/media/trash/assets", Handler: ListTrashAssetsHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/trash/assets/:assetId", Handler: GetTrashAssetHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/trash/assets/:assetId/restorations", Handler: RestoreTrashAssetHandler(serverCtx)},
			{Method: http.MethodDelete, Path: "/v1/media/trash/assets/:assetId", Handler: PurgeTrashAssetHandler(serverCtx)},

			{Method: http.MethodGet, Path: "/v1/media/trash/folders", Handler: ListTrashFoldersHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/trash/folders/:folderId", Handler: GetTrashFolderHandler(serverCtx)},
			{Method: http.MethodPost, Path: "/v1/media/trash/folders/:folderId/restorations", Handler: RestoreTrashFolderHandler(serverCtx)},
			{Method: http.MethodDelete, Path: "/v1/media/trash/folders/:folderId", Handler: PurgeTrashFolderHandler(serverCtx)},

			{Method: http.MethodPost, Path: "/v1/media/trash-purges", Handler: CreateTrashPurgeHandler(serverCtx)},
			{Method: http.MethodGet, Path: "/v1/media/operations/:operationId", Handler: GetOperationHandler(serverCtx)},
		},
	)

	if serverCtx != nil && serverCtx.LocalEngine != nil {
		server.AddRoutes(
			[]rest.Route{
				{
					Method:  http.MethodPut,
					Path:    localstore.ObjectsRoutePrefix + "/:visibility/:filename",
					Handler: localstore.ObjectPutHandler(serverCtx.LocalEngine),
				},
			},
			rest.WithTimeout(serverCtx.Config.Upload.TransferTimeout()),
			rest.WithMaxBytes(serverCtx.Config.Upload.MaxTransferBytes()),
		)
	}
}
