package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"super-app-chonburi-go/config"
	"super-app-chonburi-go/internal/domain"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	redisKeyWaterStationsAll = "chonburi:water:stations:all"
	redisTTLWaterStationsAll = 120 * time.Second
	l1TTLWaterStationsAll    = 20 * time.Second

	redisKeyActiveAlerts = "chonburi:water:alerts:active"
	redisTTLActiveAlerts = 15 * time.Second
	l1TTLActiveAlerts    = 5 * time.Second
)

type WaterLevelRepository interface {
	FetchGatewayDevices(ctx context.Context) ([]domain.GatewayRiverDevice, error)
	FetchGatewayDeviceDetail(ctx context.Context, serial string) (*domain.GatewayDeviceDetailEnvelope, error)
	FetchGatewayDeviceHistory(ctx context.Context, serial string, timeframe int) ([]domain.GatewayHistoryPoint, error)
	FetchGatewayDeviceHistoryRange(ctx context.Context, serial, startDate, endDate string) ([]domain.GatewayHistoryPoint, error)
	FetchGatewaySnapshots(ctx context.Context, serial, date string) ([]domain.GatewaySnapshotLog, error)
	InitGatewayStream(ctx context.Context, serial string) (*domain.WaterStreamResult, error)
	TerminateGatewayStream(ctx context.Context, serial string) error
	FetchActiveAlerts(ctx context.Context) ([]domain.GatewayAlertItem, error)
	RelayWebRTCOffer(ctx context.Context, serial, sdpOffer string) (string, error)
	UpdateGatewayDeviceThresholds(ctx context.Context, serial string, req *domain.UpdateStationThresholdsRequest) error

	// Persistent Metadata & Alert Settings
	UpsertRiverStationMetadata(ctx context.Context, meta *domain.RiverStationMetadata) error
	GetRiverStationMetadata(ctx context.Context, serial string) (*domain.RiverStationMetadata, error)
	GetAllRiverStationMetadata(ctx context.Context) (map[string]domain.RiverStationMetadata, error)
	GetAlertSettings(ctx context.Context) ([]domain.WeatherAlertSetting, error)
	CreateAlertSetting(ctx context.Context, item *domain.WeatherAlertSetting) error
	UpdateAlertSetting(ctx context.Context, id string, updates map[string]interface{}) (*domain.WeatherAlertSetting, error)
	DeleteAlertSetting(ctx context.Context, id string) error
	GetCardTemplates(ctx context.Context) (map[string]string, error)
	UpdateCardTemplate(ctx context.Context, severity, backgroundURL, updatedBy string) error
}

type waterLevelRepository struct {
	cfg        *config.Config
	rdb        *redis.Client
	db         *gorm.DB
	httpClient *http.Client
	sf         singleflight.Group

	l1Mu       sync.RWMutex
	l1Cache    []domain.GatewayRiverDevice
	l1CachedAt time.Time

	l1AlertsMu       sync.RWMutex
	l1AlertsCache    []domain.GatewayAlertItem
	l1AlertsCachedAt time.Time
}

func NewWaterLevelRepository(cfg *config.Config, rdb *redis.Client, db *gorm.DB) WaterLevelRepository {
	return &waterLevelRepository{
		cfg: cfg,
		rdb: rdb,
		db:  db,
		httpClient: &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 50,
				MaxConnsPerHost:     100,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

func (r *waterLevelRepository) getFromRedis(ctx context.Context, key string, target interface{}) error {
	if r.rdb == nil {
		return errors.New("redis client not configured")
	}
	val, err := r.rdb.Get(ctx, key).Bytes()
	if err != nil {
		return err
	}
	return json.Unmarshal(val, target)
}

func (r *waterLevelRepository) setInRedis(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	if r.rdb == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return r.rdb.Set(ctx, key, data, ttl).Err()
}

func (r *waterLevelRepository) buildGatewayRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	baseURL := r.cfg.RiverServiceURL
	if baseURL == "" {
		baseURL = "http://10.1.2.19:8081"
	}
	fullURL := fmt.Sprintf("%s%s", baseURL, path)

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	muniID := r.cfg.RiverMunicipalityID
	if muniID == "" {
		muniID = "c04da467-53f7-4076-93e9-54896eedb6c6"
	}
	req.Header.Set("x-gateway-meta-municipality-id", muniID)
	req.Header.Set("x-client-meta-municipality-id", muniID)
	req.Header.Set("x-client-meta-page-code", "water-level-cctv")
	req.Header.Set("x-gateway-meta-page-code", "water-level-cctv")

	return req, nil
}

func (r *waterLevelRepository) FetchGatewayDevices(ctx context.Context) ([]domain.GatewayRiverDevice, error) {
	// 1. Check L1 Memory Cache (< 1ms)
	r.l1Mu.RLock()
	if r.l1Cache != nil && time.Since(r.l1CachedAt) < l1TTLWaterStationsAll {
		cached := r.l1Cache
		r.l1Mu.RUnlock()
		return cached, nil
	}
	r.l1Mu.RUnlock()

	redisKey := fmt.Sprintf("chonburi:water:stations:%s", r.cfg.RiverMunicipalityID)
	if r.cfg.RiverMunicipalityID == "" {
		redisKey = redisKeyWaterStationsAll
	}

	// 2. Check Redis L2 Cache before Singleflight
	if r.rdb != nil {
		var cached []domain.GatewayRiverDevice
		if err := r.getFromRedis(ctx, redisKey, &cached); err == nil && len(cached) > 0 {
			r.l1Mu.Lock()
			r.l1Cache = cached
			r.l1CachedAt = time.Now()
			r.l1Mu.Unlock()
			return cached, nil
		}
	}

	// 3. Singleflight coalesce concurrent requests on cache miss
	res, err, _ := r.sf.Do("fetch_gateway_devices_"+r.cfg.RiverMunicipalityID, func() (interface{}, error) {
		// Re-check L1 in case populated while waiting for singleflight slot
		r.l1Mu.RLock()
		if r.l1Cache != nil && time.Since(r.l1CachedAt) < l1TTLWaterStationsAll {
			cached := r.l1Cache
			r.l1Mu.RUnlock()
			return cached, nil
		}
		r.l1Mu.RUnlock()

		// 4. Fetch Live from ff-river-services
		req, err := r.buildGatewayRequest(ctx, http.MethodGet, "/api/v1/river/devices", nil)
		if err != nil {
			return nil, err
		}

		resp, err := r.httpClient.Do(req)
		if err != nil {
			log.Printf("⚠️ [WaterLevelRepo] Failed to fetch live devices: %v", err)
			return nil, err
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("gateway error %d: %s", resp.StatusCode, string(body))
		}

		var devices []domain.GatewayRiverDevice
		if err := json.NewDecoder(resp.Body).Decode(&devices); err != nil {
			return nil, err
		}

		// Update L1 Cache
		r.l1Mu.Lock()
		r.l1Cache = devices
		r.l1CachedAt = time.Now()
		r.l1Mu.Unlock()

		// Update L2 Redis Cache asynchronously
		if r.rdb != nil {
			go func(d []domain.GatewayRiverDevice, key string) {
				_ = r.setInRedis(context.Background(), key, d, redisTTLWaterStationsAll)
			}(devices, redisKey)
		}

		return devices, nil
	})

	if err != nil {
		// Resilience: Return stale L1 cache if available
		r.l1Mu.RLock()
		if r.l1Cache != nil {
			cached := r.l1Cache
			r.l1Mu.RUnlock()
			return cached, nil
		}
		r.l1Mu.RUnlock()
		return nil, err
	}

	return res.([]domain.GatewayRiverDevice), nil
}

func (r *waterLevelRepository) FetchGatewayDeviceDetail(ctx context.Context, serial string) (*domain.GatewayDeviceDetailEnvelope, error) {
	path := fmt.Sprintf("/api/v1/river/devices/%s/detail", url.PathEscape(serial))
	req, err := r.buildGatewayRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("gateway error %d: %s", resp.StatusCode, string(body))
	}

	var dev domain.GatewayDeviceDetailEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&dev); err != nil {
		return nil, err
	}
	return &dev, nil
}

func (r *waterLevelRepository) FetchGatewayDeviceHistory(ctx context.Context, serial string, timeframe int) ([]domain.GatewayHistoryPoint, error) {
	if timeframe <= 0 {
		timeframe = 168 // 7 days default
	}
	startTime := time.Now().Add(-time.Duration(timeframe) * time.Hour).UTC().Format(time.RFC3339)
	endTime := time.Now().UTC().Format(time.RFC3339)

	path := fmt.Sprintf("/api/v1/river/devices/%s/stats?start=%s&end=%s",
		url.PathEscape(serial), url.QueryEscape(startTime), url.QueryEscape(endTime))
	req, err := r.buildGatewayRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("gateway error %d: %s", resp.StatusCode, string(body))
	}

	var points []domain.GatewayHistoryPoint
	if err := json.NewDecoder(resp.Body).Decode(&points); err != nil {
		return nil, err
	}
	return points, nil
}

func (r *waterLevelRepository) FetchGatewayDeviceHistoryRange(ctx context.Context, serial, startDate, endDate string) ([]domain.GatewayHistoryPoint, error) {
	q := url.Values{}
	q.Set("start", startDate)
	q.Set("end", endDate)
	path := fmt.Sprintf("/api/v1/river/devices/%s/stats?%s", url.PathEscape(serial), q.Encode())
	req, err := r.buildGatewayRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("gateway error %d: %s", resp.StatusCode, string(body))
	}

	var points []domain.GatewayHistoryPoint
	if err := json.NewDecoder(resp.Body).Decode(&points); err != nil {
		return nil, err
	}
	return points, nil
}

func (r *waterLevelRepository) FetchGatewaySnapshots(ctx context.Context, serial, date string) ([]domain.GatewaySnapshotLog, error) {
	path := fmt.Sprintf("/api/v1/river/devices/%s/snapshots", url.PathEscape(serial))
	if date != "" {
		path = fmt.Sprintf("%s?date=%s", path, url.QueryEscape(date))
	}

	req, err := r.buildGatewayRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("gateway error %d: %s", resp.StatusCode, string(body))
	}

	var logs []domain.GatewaySnapshotLog
	if err := json.NewDecoder(resp.Body).Decode(&logs); err != nil {
		return nil, err
	}
	return logs, nil
}

func (r *waterLevelRepository) InitGatewayStream(ctx context.Context, serial string) (*domain.WaterStreamResult, error) {
	path := fmt.Sprintf("/api/v1/river/devices/%s/stream", url.PathEscape(serial))
	req, err := r.buildGatewayRequest(ctx, http.MethodPost, path, nil)
	if err != nil {
		return nil, err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result domain.WaterStreamResult
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		_ = json.NewDecoder(resp.Body).Decode(&result)
		result.Success = true
		return &result, nil
	}

	body, _ := io.ReadAll(resp.Body)
	return &domain.WaterStreamResult{
		Success: false,
		Message: string(body),
	}, nil
}

func (r *waterLevelRepository) TerminateGatewayStream(ctx context.Context, serial string) error {
	path := fmt.Sprintf("/api/v1/river/devices/%s/stream", url.PathEscape(serial))
	req, err := r.buildGatewayRequest(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func (r *waterLevelRepository) FetchActiveAlerts(ctx context.Context) ([]domain.GatewayAlertItem, error) {
	// 1. Check L1 Memory Cache (< 1ms)
	r.l1AlertsMu.RLock()
	if r.l1AlertsCache != nil && time.Since(r.l1AlertsCachedAt) < l1TTLActiveAlerts {
		cached := r.l1AlertsCache
		r.l1AlertsMu.RUnlock()
		return cached, nil
	}
	r.l1AlertsMu.RUnlock()

	// 2. Check L2 Redis Cache (< 2ms)
	if r.rdb != nil {
		var cached []domain.GatewayAlertItem
		if err := r.getFromRedis(ctx, redisKeyActiveAlerts, &cached); err == nil && len(cached) > 0 {
			r.l1AlertsMu.Lock()
			r.l1AlertsCache = cached
			r.l1AlertsCachedAt = time.Now()
			r.l1AlertsMu.Unlock()
			return cached, nil
		}
	}

	// 3. Singleflight coalesce concurrent calls during high-load alerts
	res, err, _ := r.sf.Do("fetch_active_alerts", func() (interface{}, error) {
		baseURL := r.cfg.RiverServiceURL
		if baseURL == "" {
			baseURL = "http://10.1.2.19:8081"
		}
		path := fmt.Sprintf("%s/api/v1/internal/alerts/active", baseURL)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}

		resp, err := r.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("alerts error %d: %s", resp.StatusCode, string(body))
		}

		var alerts []domain.GatewayAlertItem
		if err := json.NewDecoder(resp.Body).Decode(&alerts); err != nil {
			return nil, err
		}

		// Update L1
		r.l1AlertsMu.Lock()
		r.l1AlertsCache = alerts
		r.l1AlertsCachedAt = time.Now()
		r.l1AlertsMu.Unlock()

		// Update L2 Redis Cache asynchronously
		if r.rdb != nil {
			go func(a []domain.GatewayAlertItem) {
				_ = r.setInRedis(context.Background(), redisKeyActiveAlerts, a, redisTTLActiveAlerts)
			}(alerts)
		}

		return alerts, nil
	})

	if err != nil {
		// Return stale L1 cache if available (Resilience)
		r.l1AlertsMu.RLock()
		if r.l1AlertsCache != nil {
			cached := r.l1AlertsCache
			r.l1AlertsMu.RUnlock()
			return cached, nil
		}
		r.l1AlertsMu.RUnlock()
		return nil, err
	}

	return res.([]domain.GatewayAlertItem), nil
}

func (r *waterLevelRepository) RelayWebRTCOffer(ctx context.Context, serial, sdpOffer string) (string, error) {
	primaryURL := r.cfg.RiverGo2RTCURL
	if primaryURL == "" {
		primaryURL = "http://10.1.2.7:1984"
	}
	publicFallback := "https://cctv.mueangsmart.com"

	targetURL := fmt.Sprintf("%s/api/webrtc?src=%s", primaryURL, url.QueryEscape(serial))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, strings.NewReader(sdpOffer))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/sdp")
	req.Header.Set("Origin", primaryURL)

	resp, err := r.httpClient.Do(req)
	if err != nil || (resp != nil && resp.StatusCode != http.StatusOK) {
		if resp != nil {
			_ = resp.Body.Close()
		}
		// Only attempt fallback if primary is distinct from public fallback
		if !strings.HasPrefix(primaryURL, publicFallback) {
			fallbackURL := fmt.Sprintf("%s/api/webrtc?src=%s", publicFallback, url.QueryEscape(serial))
			req2, err2 := http.NewRequestWithContext(ctx, http.MethodPost, fallbackURL, strings.NewReader(sdpOffer))
			if err2 == nil {
				req2.Header.Set("Content-Type", "application/sdp")
				req2.Header.Set("Origin", publicFallback)
				resp2, err2 := r.httpClient.Do(req2)
				if err2 == nil {
					defer resp2.Body.Close()
					if resp2.StatusCode == http.StatusOK {
						sdpAnswer, _ := io.ReadAll(resp2.Body)
						return string(sdpAnswer), nil
					}
				}
			}
		}
		if err != nil {
			return "", fmt.Errorf("webrtc offer failed: %w", err)
		}
		return "", fmt.Errorf("webrtc offer failed with status %d", resp.StatusCode)
	}
	defer resp.Body.Close()

	sdpAnswer, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(sdpAnswer), nil
}

func (r *waterLevelRepository) UpdateGatewayDeviceThresholds(ctx context.Context, serial string, req *domain.UpdateStationThresholdsRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal thresholds request: %w", err)
	}

	path := fmt.Sprintf("/api/v1/river/devices/%s/thresholds", url.PathEscape(serial))
	httpReq, err := r.buildGatewayRequest(ctx, http.MethodPut, path, body)
	if err != nil {
		return err
	}

	resp, err := r.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("update thresholds gateway call failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gateway returned status %d: %s", resp.StatusCode, string(respBody))
	}

	// Invalidate local memory and Redis caches
	r.l1Mu.Lock()
	r.l1Cache = nil
	r.l1Mu.Unlock()

	if r.rdb != nil {
		_ = r.rdb.Del(ctx, redisKeyWaterStationsAll).Err()
	}

	return nil
}

// --- Persistent River Station Metadata ---

func (r *waterLevelRepository) UpsertRiverStationMetadata(ctx context.Context, meta *domain.RiverStationMetadata) error {
	if r.db == nil || meta == nil || meta.Serial == "" {
		return nil
	}
	meta.UpdatedAt = time.Now()
	err := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "serial"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"custom_name", "pole_code", "landmark_desc", "subdistrict", "district",
			"admin_zone", "latitude", "longitude", "updated_by", "updated_at",
		}),
	}).Create(meta).Error

	// Invalidate L1 & Redis caches so changes take effect immediately
	r.l1Mu.Lock()
	r.l1Cache = nil
	r.l1Mu.Unlock()

	if r.rdb != nil {
		_ = r.rdb.Del(ctx, fmt.Sprintf("chonburi:water:stations:%s", r.cfg.RiverMunicipalityID)).Err()
	}

	return err
}

func (r *waterLevelRepository) GetRiverStationMetadata(ctx context.Context, serial string) (*domain.RiverStationMetadata, error) {
	if r.db == nil {
		return nil, fmt.Errorf("database connection unavailable")
	}
	var meta domain.RiverStationMetadata
	err := r.db.WithContext(ctx).Where("serial = ?", serial).First(&meta).Error
	if err != nil {
		return nil, err
	}
	return &meta, nil
}

func (r *waterLevelRepository) GetAllRiverStationMetadata(ctx context.Context) (map[string]domain.RiverStationMetadata, error) {
	result := make(map[string]domain.RiverStationMetadata)
	if r.db == nil {
		return result, nil
	}
	var list []domain.RiverStationMetadata
	if err := r.db.WithContext(ctx).Find(&list).Error; err != nil {
		return result, err
	}
	for _, item := range list {
		result[item.Serial] = item
	}
	return result, nil
}

// --- River/Water Level Alert Notification Settings CRUD ---

func (r *waterLevelRepository) GetAlertSettings(ctx context.Context) ([]domain.WeatherAlertSetting, error) {
	if r.db == nil {
		return nil, fmt.Errorf("database connection unavailable")
	}
	var settings []domain.WeatherAlertSetting
	err := r.db.WithContext(ctx).Where("module_key = ?", "water_level").Order("created_at DESC").Find(&settings).Error
	return settings, err
}

func (r *waterLevelRepository) CreateAlertSetting(ctx context.Context, item *domain.WeatherAlertSetting) error {
	if r.db == nil {
		return fmt.Errorf("database connection unavailable")
	}
	if item.ID == "" {
		item.ID = fmt.Sprintf("WTR-%03d", time.Now().UnixNano()%1000)
	}
	item.ModuleKey = "water_level"
	item.CreatedAt = time.Now()
	item.UpdatedAt = time.Now()
	return r.db.WithContext(ctx).Create(item).Error
}

func (r *waterLevelRepository) UpdateAlertSetting(ctx context.Context, id string, updates map[string]interface{}) (*domain.WeatherAlertSetting, error) {
	if r.db == nil {
		return nil, fmt.Errorf("database connection unavailable")
	}
	updates["updated_at"] = time.Now()
	var setting domain.WeatherAlertSetting
	if err := r.db.WithContext(ctx).Where("id = ? AND module_key = ?", id, "water_level").First(&setting).Error; err != nil {
		return nil, err
	}
	if err := r.db.WithContext(ctx).Model(&setting).Updates(updates).Error; err != nil {
		return nil, err
	}
	r.db.WithContext(ctx).Where("id = ? AND module_key = ?", id, "water_level").First(&setting)
	return &setting, nil
}

func (r *waterLevelRepository) DeleteAlertSetting(ctx context.Context, id string) error {
	if r.db == nil {
		return fmt.Errorf("database connection unavailable")
	}
	return r.db.WithContext(ctx).Where("id = ? AND module_key = ?", id, "water_level").Delete(&domain.WeatherAlertSetting{}).Error
}

// --- River Card Templates Management ---

func (r *waterLevelRepository) GetCardTemplates(ctx context.Context) (map[string]string, error) {
	minioBase := os.Getenv("MINIO_PUBLIC_BASE_URL")
	if minioBase == "" {
		minioBase = "https://uat-super-app-chonburi-api.mueangsmart.com"
	}
	bucket := os.Getenv("MINIO_BUCKET")
	if bucket == "" {
		bucket = "super-app-assets"
	}
	baseURL := fmt.Sprintf("%s/%s/weather-templates", strings.TrimRight(minioBase, "/"), bucket)

	result := map[string]string{
		"info":    fmt.Sprintf("%s/bg_info_cinematic.jpg", baseURL),
		"warning": fmt.Sprintf("%s/bg_warning_cinematic.jpg", baseURL),
		"danger":  fmt.Sprintf("%s/bg_danger_cinematic.jpg", baseURL),
	}
	if r.db == nil {
		return result, nil
	}
	var templates []domain.WaterCardTemplate
	if err := r.db.WithContext(ctx).Find(&templates).Error; err == nil {
		for _, t := range templates {
			if t.BackgroundURL != "" {
				result[t.Severity] = t.BackgroundURL
			}
		}
	}
	return result, nil
}

func (r *waterLevelRepository) UpdateCardTemplate(ctx context.Context, severity, backgroundURL, updatedBy string) error {
	if r.db == nil {
		return fmt.Errorf("database connection unavailable")
	}
	template := domain.WaterCardTemplate{
		Severity:      severity,
		BackgroundURL: backgroundURL,
		UpdatedBy:     updatedBy,
		UpdatedAt:     time.Now(),
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "severity"}},
		DoUpdates: clause.AssignmentColumns([]string{"background_url", "updated_by", "updated_at"}),
	}).Create(&template).Error
}
