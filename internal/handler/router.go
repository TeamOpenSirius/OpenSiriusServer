package handler

import (
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/service"
	"github.com/gin-gonic/gin"
)

// RegisterAllRoutes mounts all core OpenSiriusServer game HTTP routes onto r.
func RegisterAllRoutes(r *gin.Engine, svc *service.Container) {
	// Environment, Maintenance, Account, Login, Data, Home, Player, Profiles, Payments
	RegisterEnvMaintenanceRoutes(r, svc)
	RegisterAccountLoginRoutes(r, svc)
	RegisterDataHomeRoutes(r, svc)
	RegisterPlayerProfileRoutes(r, svc)

	// Characters, Posters, Accessories, Parties, Lessons, Items, Possessions, Inboxes
	RegisterCharactersRoutes(r, svc)
	RegisterPostersAccessoriesRoutes(r, svc)
	RegisterPartiesLessonsRoutes(r, svc)
	RegisterItemsInboxesRoutes(r, svc)

	// Lives, Auditions, Leagues, TripleCast, MultiRooms
	RegisterLivesRoutes(r, svc)
	RegisterAuditionsLeaguesRoutes(r, svc)
	RegisterTripleCastMultiRoomsRoutes(r, svc)

	// Gachas, Shops, FlashSale, Roulettes, Events, Missions, Episodes, Comics, Social, Circles, Photos
	RegisterGachaShopRoutes(r, svc)
	RegisterEventsMissionsRoutes(r, svc)
	RegisterEpisodesComicsRoutes(r, svc)
	RegisterSocialCirclesRoutes(r, svc)
	RegisterPhotosRoutes(r, svc)
}
