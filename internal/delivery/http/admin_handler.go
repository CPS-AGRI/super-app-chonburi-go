package http

import (
	"strconv"
	"super-app-chonburi-go/internal/domain"
	"super-app-chonburi-go/pkg/jwtutil"

	"github.com/gofiber/fiber/v3"
)

type AdminHandler struct {
	adminUseCase domain.AdminUseCase
}

func NewAdminHandler(adminUseCase domain.AdminUseCase) *AdminHandler {
	return &AdminHandler{adminUseCase: adminUseCase}
}

func (h *AdminHandler) RegisterRoutes(router fiber.Router) {
	group := router.Group("/admins", jwtutil.RequireAuth())
	group.Get("", h.GetAdmins)
	group.Get("/:id", h.GetAdminByID)
	group.Post("", h.CreateAdmin)
	group.Post("/:id/resend-activation", h.ResendActivation)
	group.Put("/:id", h.UpdateAdmin)
	group.Delete("/:id", h.DeleteAdmin)
}

func (h *AdminHandler) GetAdmins(c fiber.Ctx) error {
	pageNumberStr := c.Query("page_number")
	if pageNumberStr == "" {
		pageNumberStr = c.Query("pageNumber", "1")
	}
	pageNumber, _ := strconv.Atoi(pageNumberStr)
	if pageNumber <= 0 {
		pageNumber = 1
	}

	pageSizeStr := c.Query("page_size")
	if pageSizeStr == "" {
		pageSizeStr = c.Query("pageSize", "20")
	}
	pageSize, _ := strconv.Atoi(pageSizeStr)
	if pageSize <= 0 {
		pageSize = 20
	} else if pageSize > 1000 {
		pageSize = 1000
	}

	query := domain.AdminQuery{
		PageNumber: pageNumber,
		PageSize:   pageSize,
		Email:      c.Query("email"),
		Name:       c.Query("name"),
	}

	response, err := h.adminUseCase.GetAdmins(query)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, response)
}

func (h *AdminHandler) GetAdminByID(c fiber.Ctx) error {
	id := c.Params("id")
	if id == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID is required"})
	}

	admin, err := h.adminUseCase.GetAdminByID(id)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, admin)
}

func (h *AdminHandler) CreateAdmin(c fiber.Ctx) error {
	var admin domain.Admin
	if err := c.Bind().JSON(&admin); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "JSON Bind Error: " + err.Error()})
	}

	if err := h.adminUseCase.CreateAdmin(&admin); err != nil {
		if err.Error() == "email already exists" {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "อีเมลนี้มีอยู่ในระบบแล้ว กรุณาใช้อีเมลอื่น"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, admin)
}

func (h *AdminHandler) UpdateAdmin(c fiber.Ctx) error {
	id := c.Params("id")
	var admin domain.Admin
	if err := c.Bind().JSON(&admin); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid input"})
	}
	admin.ID = id

	if err := h.adminUseCase.UpdateAdmin(&admin); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, admin)
}

func (h *AdminHandler) DeleteAdmin(c fiber.Ctx) error {
	id := c.Params("id")

	// Prevent self-deletion
	if claims, ok := c.Locals("user").(*jwtutil.CustomClaims); ok && claims != nil {
		if claims.ID == id {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": "ไม่สามารถลบบัญชีของตนเองได้ (Cannot delete your own account)",
			})
		}
	}

	if err := h.adminUseCase.DeleteAdmin(id); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, fiber.Map{"status": "deleted"})
}

func (h *AdminHandler) ResendActivation(c fiber.Ctx) error {
	id := c.Params("id")
	if id == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "ID is required"})
	}

	link, err := h.adminUseCase.ResendActivation(id)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}

	return SuccessResponse(c, fiber.Map{
		"message":         "ส่งอีเมลคำเชิญและสร้างลิงก์สำเร็จ",
		"activation_link": link,
	})
}
