package main

import (
	"log"
	"strings"
	"time"

	"super-app-chonburi-go/config"
	delivery "super-app-chonburi-go/internal/delivery/http"
	"super-app-chonburi-go/internal/delivery/http/middleware"
	"super-app-chonburi-go/internal/repository"
	"super-app-chonburi-go/internal/usecase"
	"super-app-chonburi-go/pkg/crypto"
	"super-app-chonburi-go/pkg/database"
	"super-app-chonburi-go/pkg/mail"
	"super-app-chonburi-go/pkg/redis"
	"super-app-chonburi-go/pkg/storage"
	minioStorage "super-app-chonburi-go/pkg/storage/minio"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/static"
)

func main() {
	cfg := config.LoadConfig()

	if err := crypto.InitPIDCipher(cfg.PIDEncryptionKey, cfg.PIDHmacSecret); err != nil {
		log.Printf("⚠️ Warning: Initializing PID Cipher with fallback dev key: %v", err)
	} else {
		log.Println("🔒 PDPA High-Security AES-256-GCM PID Cipher Initialized Successfully")
	}

	database.ConnectDB(cfg)
	redis.ConnectRedis(cfg)

	minioClient, err := minioStorage.NewClient(cfg.MinIO)
	if err != nil {
		log.Fatalf("Fatal: Failed to initialize MinIO client: %v", err)
	}

	app := fiber.New(fiber.Config{
		AppName:      "Super App Chonburi Backend (MueangSmart)",
		BodyLimit:    100 * 1024 * 1024,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	})

	app.Use(recover.New())
	app.Use(helmet.New())
	app.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed,
	}))
	if cfg.AppEnv == "production" {
		app.Use(logger.New(logger.Config{
			Format: `{"time":"${time}","status":${status},"latency":"${latency}","ip":"${ip}","method":"${method}","path":"${path}"}` + "\n",
		}))
	} else {
		app.Use(logger.New())
	}

	app.Get("/", func(c fiber.Ctx) error {
		return c.SendString("Super App Chonburi API (MueangSmart Core) is running...")
	})

	app.Get("/uploads/*", static.New("./uploads"))
	origins := strings.Split(cfg.CORSAllowedOrigins, ",")
	for i := range origins {
		origins[i] = strings.TrimSpace(origins[i])
	}

	app.Use(cors.New(cors.Config{
		AllowOriginsFunc: func(origin string) bool {
			for _, o := range origins {
				if o == "*" || o == origin {
					return true
				}
			}
			return false
		},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization", "X-Requested-With", "X-M2M-Key", "X-Timestamp", "X-Nonce", "X-Signature"},
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowCredentials: true,
	}))

	adminRepo := repository.NewAdminRepository(database.DB)
	adminRoleRepo := repository.NewAdminRoleRepository(database.DB)
	deptRepo := repository.NewDepartmentRepository(database.DB)
	rtRepo := repository.NewRefreshTokenRepository(database.DB)
	complaintRepo := repository.NewComplaintRepository(database.DB)
	moduleRepo := repository.NewModuleRepository(database.DB)
	moduleTypeRepo := repository.NewModuleTypeRepository(database.DB)
	muniRepo := repository.NewMunicipalityRepository(database.DB)
	muniBankRepo := repository.NewMunicipalityBankRepository(database.DB)
	muniWorkScheduleRepo := repository.NewMunicipalityWorkScheduleRepository(database.DB)
	dashboardRepo := repository.NewDashboardRepository(database.DB)
	taxNewRepo := repository.NewTaxNewRepository(database.DB)
	publicRelationRepo := repository.NewPublicRelationRepository(database.DB)
	verificationRepo := repository.NewVerificationRepository(database.DB)
	cctvRepo := repository.NewCCTVRepository(database.DB)
	auditRepo := repository.NewAuditLogRepository(database.DB)
	kpiRepo := repository.NewKPILogRepository(database.DB)
	kpiLogger := usecase.NewAsyncKPILogger(kpiRepo)
	defer kpiLogger.Close()

	emailSender := mail.NewEmailSender(cfg.MailRelayURL, cfg.MailRelaySecret, cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPEmail, cfg.SMTPPassword)
	storageProvider := storage.NewMinIOStorage(minioClient)

	authUC := usecase.NewAuthUseCase(adminRepo, rtRepo, emailSender, cfg.FrontendURL)
	adminUC := usecase.NewAdminUseCase(adminRepo, emailSender, cfg.FrontendURL)
	adminRoleUC := usecase.NewAdminRoleUseCase(adminRoleRepo)
	deptUC := usecase.NewDepartmentUseCase(deptRepo)
	complaintUC := usecase.NewComplaintUseCaseWithAudit(complaintRepo, adminRepo, muniRepo, kpiLogger, auditRepo)
	kpiUC := usecase.NewKPIUseCase(kpiRepo)
	moduleUC := usecase.NewModuleUseCase(moduleRepo, adminRepo)
	moduleTypeUC := usecase.NewModuleTypeUseCase(moduleTypeRepo)
	muniUC := usecase.NewMunicipalityUseCase(muniRepo, storageProvider)
	muniBankUC := usecase.NewMunicipalityBankUseCase(muniBankRepo)
	muniWorkScheduleUC := usecase.NewMunicipalityWorkScheduleUseCase(muniWorkScheduleRepo)
	dashboardUC := usecase.NewDashboardUseCase(dashboardRepo)
	taxNewUC := usecase.NewTaxNewUseCase(taxNewRepo, emailSender, "")
	publicRelationUC := usecase.NewPublicRelationUseCase(publicRelationRepo, adminRepo, storageProvider, database.DB, kpiLogger)
	verificationUC := usecase.NewVerificationUseCase(verificationRepo, auditRepo)
	cctvUC := usecase.NewCCTVUseCaseWithChecker(cctvRepo, cfg.CCTVCheckerURL, cfg.CCTVCheckerSecret)
	weatherAccountRepo := repository.NewWeatherAccountRepository(database.DB)
	weatherAccountUC := usecase.NewWeatherAccountUseCase(weatherAccountRepo)

	// Start CCTV Snapshot & Healthcheck Workers only when explicitly enabled
	// (In Production, dedicated cctv-checker service handles CCTV health probing)
	if cfg.CCTVSnapshotEnabled {
		usecase.StartSnapshotWorker(database.DB, storageProvider)
	}
	if cfg.CCTVHealthCheckEnabled {
		usecase.StartCCTVHealthCheckWorker(database.DB)
	}

	authHandler := delivery.NewAuthHandler(authUC)
	uploadHandler := delivery.NewUploadHandler(minioClient, cfg.MinIO)
	adminHandler := delivery.NewAdminHandler(adminUC)
	adminRoleHandler := delivery.NewAdminRoleHandler(adminRoleUC)
	deptHandler := delivery.NewDepartmentHandler(deptUC)
	complaintHandler := delivery.NewComplaintHandler(complaintUC, deptUC)
	kpiHandler := delivery.NewKPIHandler(kpiUC)
	moduleHandler := delivery.NewModuleHandler(moduleUC)
	moduleTypeHandler := delivery.NewModuleTypeHandler(moduleTypeUC)
	muniHandler := delivery.NewMunicipalityHandler(muniUC)
	muniBankHandler := delivery.NewMunicipalityBankHandler(muniBankUC)
	muniWorkScheduleHandler := delivery.NewMunicipalityWorkScheduleHandler(muniWorkScheduleUC)
	dashboardHandler := delivery.NewDashboardHandler(dashboardUC)
	taxNewHandler := delivery.NewTaxNewHandler(taxNewUC, storageProvider)
	publicRelationHandler := delivery.NewPublicRelationHandler(publicRelationUC)
	verificationHandler := delivery.NewVerificationHandler(verificationUC)
	cctvHandler := delivery.NewCCTVHandler(cctvUC)
	weatherAccountHandler := delivery.NewWeatherAccountHandler(weatherAccountUC)

	// Water Level Module (Consolidated from IoT Core Gateway / River Microservice)
	waterLevelRepo := repository.NewWaterLevelRepository(cfg, redis.Client, database.DB)
	waterLevelUC := usecase.NewWaterLevelUseCase(waterLevelRepo)
	waterLevelHandler := delivery.NewWaterLevelHandler(waterLevelUC)

	// Weather & Sense Module (Consolidated from Fahfon Weather Upstream & Pattaya 165 Registry)
	weatherRepo := repository.NewWeatherRepository(database.DB, cfg, redis.Client)
	weatherUC := usecase.NewWeatherUseCase(weatherRepo)
	weatherHandler := delivery.NewWeatherHandler(weatherUC)

	fcmWorkerPool := usecase.InitGlobalFCMWorkerPool(5000, 30)
	notificationHandler := delivery.NewNotificationHandler(database.DB, fcmWorkerPool)

	api := app.Group("/api/v1")
	api.Use(middleware.AuditLog(auditRepo))
	api.Use(middleware.DenyExecutivesMutation())

	authHandler.RegisterRoutes(api)
	uploadHandler.RegisterRoutes(app)
	adminHandler.RegisterRoutes(api)
	adminRoleHandler.RegisterRoutes(api)
	deptHandler.RegisterRoutes(api)
	complaintHandler.RegisterRoutes(api)
	kpiHandler.RegisterRoutes(api)
	moduleHandler.RegisterRoutes(api)
	moduleTypeHandler.RegisterRoutes(api)
	muniBankHandler.RegisterRoutes(api)
	muniWorkScheduleHandler.RegisterRoutes(api)
	muniHandler.RegisterRoutes(api)
	dashboardHandler.RegisterRoutes(api)
	taxNewHandler.RegisterRoutes(api)
	publicRelationHandler.RegisterRoutes(api)
	publicRelationHandler.RegisterGlobalRoutes(api)
	verificationHandler.RegisterRoutes(api)
	cctvHandler.RegisterRoutes(api)
	notificationHandler.RegisterRoutes(api)
	weatherAccountHandler.RegisterRoutes(api)

	// Register Weather, Water Level, and Internal CCTV sync endpoints protected by M2M HMAC-SHA256 & JWT Bearer
	protected := api.Group("", middleware.M2MOrJWT(cfg))
	weatherHandler.RegisterRoutes(protected)
	waterLevelHandler.RegisterRoutes(protected)
	cctvHandler.RegisterInternalRoutes(protected)

	port := ":" + cfg.AppPort
	log.Printf("🚀 Server is starting on http://localhost%s", port)

	if err := app.Listen(port); err != nil {
		log.Fatalf("Fatal: Could not start server: %v", err)
	}
}
