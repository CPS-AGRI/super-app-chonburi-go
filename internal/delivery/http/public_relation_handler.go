package http

import (
	"errors"
	"log"
	"strconv"
	"strings"
	"super-app-chonburi-go/internal/domain"
	"super-app-chonburi-go/pkg/jwtutil"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type PublicRelationHandler struct {
	uc domain.PublicRelationUseCase
}

func NewPublicRelationHandler(uc domain.PublicRelationUseCase) *PublicRelationHandler {
	return &PublicRelationHandler{uc: uc}
}

func (h *PublicRelationHandler) RegisterRoutes(router fiber.Router) {
	// Public routes (No authentication required - used by Web App SSR, Open Graph crawlers, and public visitors)
	router.Get("/public-relations/news/:id", h.GetPublicByID)
	router.Get("/public/news/:id", h.GetPublicByID)

	group := router.Group("/modules/:moduleId/public-relations")
	group.Use(jwtutil.RequireAuth())

	group.Get("/dashboard", h.GetDashboardStats)
	group.Get("/types", h.GetAvailableTypes)

	group.Get("/notifications", h.GetPaginatedNotifications)
	group.Get("/notifications/histories", h.GetNotificationHistories)
	group.Get("/notifications/:id", h.GetNotificationByID)
	group.Post("/notifications", h.CreateNotification)
	group.Put("/notifications/:id", h.UpdateNotification)
	group.Delete("/notifications/:id", h.DeleteNotification)

	group.Get("/", h.GetPaginated)
	group.Get("/:id", h.GetByID)
	group.Post("/", h.Create)
	group.Post("/import-facebook", h.ImportFacebook)
	group.Put("/:id", h.Update)
	group.Delete("/:id", h.Delete)
	group.Put("/:id/comments/:commentId/hide", h.HideComment)
	group.Put("/:id/comments/:commentId/show", h.ShowComment)
}

func (h *PublicRelationHandler) RegisterGlobalRoutes(router fiber.Router) {
	group := router.Group("/welcome-screen")
	group.Use(jwtutil.RequireAuth())
	group.Get("/", h.GetWelcomeScreens)
	group.Put("/", h.UploadWelcomeScreen)
	group.Delete("/:id", h.DeleteWelcomeScreen)
}

func (h *PublicRelationHandler) GetDashboardStats(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	stats, err := h.uc.GetDashboardStats(moduleId)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	popular, _ := h.uc.GetPopularNews(moduleId, 5)
	expiring, _ := h.uc.GetExpiringNews(moduleId, 5)

	return c.JSON(fiber.Map{
		"success": true,
		"data": fiber.Map{
			"stats":    stats,
			"popular":  popular,
			"expiring": expiring,
		},
	})
}

func (h *PublicRelationHandler) GetAvailableTypes(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	metadata, err := h.uc.GetAvailableTypes(moduleId)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{
		"success": true,
		"data":    metadata,
	})
}

func (h *PublicRelationHandler) GetPaginated(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	page, _ := strconv.Atoi(c.Query("page_number", "1"))
	size, _ := strconv.Atoi(c.Query("page_size", "10"))
	title := c.Query("title")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	var titlePtr *string
	if title != "" {
		titlePtr = &title
	}
	var startPtr *string
	if startDate != "" {
		startPtr = &startDate
	}
	var endPtr *string
	if endDate != "" {
		endPtr = &endDate
	}

	query := domain.PublicRelationQuery{
		PageNumber: page,
		PageSize:   size,
		Title:      titlePtr,
		StartDate:  startPtr,
		EndDate:    endPtr,
	}

	res, err := h.uc.GetPaginated(moduleId, query)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) GetByID(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")
	log.Printf("[DEBUG] PublicRelation GetByID called. moduleId: %s, id: %s", moduleId, id)

	res, err := h.uc.GetByID(moduleId, id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if res == nil {
		return c.Status(404).JSON(fiber.Map{"error": "public relation not found"})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) GetPublicByID(c fiber.Ctx) error {
	id := c.Params("id")
	if id == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "id is required"})
	}

	res, err := h.uc.GetPublicByID(id)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	if res == nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "news not found"})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) Create(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var pr domain.PublicRelation
	if err := c.Bind().JSON(&pr); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	pr.ModuleId = uuid.MustParse(moduleId)

	if err := h.uc.Create(&pr, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.Status(201).JSON(fiber.Map{"success": true, "data": pr})
}

func (h *PublicRelationHandler) ImportFacebook(c fiber.Ctx) error {
	var req domain.ImportFacebookRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "ข้อมูลคำขอไม่ถูกต้อง",
		})
	}

	if strings.TrimSpace(req.URL) == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "กรุณาระบุ URL โพสต์ Facebook",
		})
	}

	result, err := h.uc.ImportFacebook(c.Context(), req)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": err.Error(),
		})
	}

	return c.JSON(fiber.Map{
		"success": true,
		"data":    result,
	})
}

func (h *PublicRelationHandler) Update(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var pr domain.PublicRelation
	if err := c.Bind().JSON(&pr); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	pr.ID = uuid.MustParse(id)
	pr.ModuleId = uuid.MustParse(moduleId)

	if err := h.uc.Update(&pr, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": pr})
}

func (h *PublicRelationHandler) Delete(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	if err := h.uc.Delete(moduleId, id, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "message": "deleted successfully"})
}

func (h *PublicRelationHandler) HideComment(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	prId := c.Params("id")
	commentId := c.Params("commentId")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	if err := h.uc.HideComment(moduleId, prId, commentId, userClaims.ID); err != nil {
		if errors.Is(err, domain.ErrPRCommentNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "message": "comment hidden successfully"})
}

func (h *PublicRelationHandler) ShowComment(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	prId := c.Params("id")
	commentId := c.Params("commentId")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	if err := h.uc.ShowComment(moduleId, prId, commentId, userClaims.ID); err != nil {
		if errors.Is(err, domain.ErrPRCommentNotFound) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "message": "comment shown successfully"})
}

func (h *PublicRelationHandler) GetPaginatedNotifications(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	log.Printf("[DEBUG] PublicRelation GetPaginatedNotifications called. moduleId: %s", moduleId)
	page, _ := strconv.Atoi(c.Query("page_number", "1"))
	size, _ := strconv.Atoi(c.Query("page_size", "10"))
	title := c.Query("title")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	var titlePtr *string
	if title != "" {
		titlePtr = &title
	}
	var startPtr *string
	if startDate != "" {
		startPtr = &startDate
	}
	var endPtr *string
	if endDate != "" {
		endPtr = &endDate
	}

	query := domain.PublicRelationNotificationQuery{
		PageNumber: page,
		PageSize:   size,
		Title:      titlePtr,
		StartDate:  startPtr,
		EndDate:    endPtr,
	}

	res, err := h.uc.GetPaginatedNotifications(moduleId, query, false)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) GetNotificationHistories(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	page, _ := strconv.Atoi(c.Query("page_number", "1"))
	size, _ := strconv.Atoi(c.Query("page_size", "10"))
	title := c.Query("title")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	var titlePtr *string
	if title != "" {
		titlePtr = &title
	}
	var startPtr *string
	if startDate != "" {
		startPtr = &startDate
	}
	var endPtr *string
	if endDate != "" {
		endPtr = &endDate
	}

	query := domain.PublicRelationNotificationQuery{
		PageNumber: page,
		PageSize:   size,
		Title:      titlePtr,
		StartDate:  startPtr,
		EndDate:    endPtr,
	}

	res, err := h.uc.GetPaginatedNotifications(moduleId, query, true)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) GetNotificationByID(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")

	res, err := h.uc.GetNotificationByID(moduleId, id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if res == nil {
		return c.Status(404).JSON(fiber.Map{"error": "notification not found"})
	}

	return c.JSON(fiber.Map{"success": true, "data": res})
}

func (h *PublicRelationHandler) CreateNotification(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var dto CreateNotificationRequest
	if err := c.Bind().JSON(&dto); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	req := domain.CreateNotificationCompositeRequest{
		Title:            dto.Title,
		Description:      dto.Description,
		SendDate:         dto.SendDate,
		Type:             dto.Type,
		Status:           dto.Status,
		PublicRelationId: dto.PublicRelationId,
	}

	if dto.CreateNews != nil {
		images := make([]domain.PublicRelationImage, 0, len(dto.CreateNews.Images))
		for _, img := range dto.CreateNews.Images {
			images = append(images, domain.PublicRelationImage{Url: img.Url})
		}
		req.CreateNews = &domain.CreateNewsInlinePayload{
			Title:         dto.CreateNews.Title,
			DescriptionTh: dto.CreateNews.DescriptionTh,
			DescriptionEn: dto.CreateNews.DescriptionEn,
			Type:          dto.CreateNews.Type,
			Priority:      dto.CreateNews.Priority,
			StartDate:     dto.CreateNews.StartDate.Format("2006-01-02T15:04:05Z07:00"),
			EndDate:       dto.CreateNews.EndDate.Format("2006-01-02T15:04:05Z07:00"),
			Status:        dto.CreateNews.Status,
			Images:        images,
		}
	}

	notif, err := h.uc.CreateNotificationComposite(moduleId, req, userClaims.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.Status(201).JSON(fiber.Map{"success": true, "data": notif})
}


func (h *PublicRelationHandler) UpdateNotification(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var n domain.PublicRelationNotification
	if err := c.Bind().JSON(&n); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}
	n.ID = uuid.MustParse(id)
	n.ModuleId = uuid.MustParse(moduleId)

	if err := h.uc.UpdateNotification(&n, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": n})
}

func (h *PublicRelationHandler) DeleteNotification(c fiber.Ctx) error {
	moduleId := c.Params("moduleId")
	id := c.Params("id")
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	if err := h.uc.DeleteNotification(moduleId, id, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "message": "deleted successfully"})
}

func (h *PublicRelationHandler) GetWelcomeScreens(c fiber.Ctx) error {
	screens, err := h.uc.GetWelcomeScreens()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"success": true, "data": screens})
}

func (h *PublicRelationHandler) UploadWelcomeScreen(c fiber.Ctx) error {
	userClaims, ok := c.Locals("user").(*jwtutil.CustomClaims)
	if !ok {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
	}

	var screen domain.MunicipalityWelcomeScreen
	if err := c.Bind().JSON(&screen); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if err := h.uc.UploadWelcomeScreen(&screen, userClaims.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	return c.JSON(fiber.Map{"success": true, "data": screen})
}

func (h *PublicRelationHandler) DeleteWelcomeScreen(c fiber.Ctx) error {
	id := c.Params("id")
	if id == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "id is required"})
	}
	if err := h.uc.DeleteWelcomeScreen(id); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"success": true})
}
