package settings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

func setupAdminSchedulerTest(t *testing.T) *fakeMongoClient {
	t.Helper()
	client, _ := setupSettingsTest(t)
	originalRedis := getAdminRedisClient
	getAdminRedisClient = func() *redis.Client { return nil }
	t.Cleanup(func() { getAdminRedisClient = originalRedis })
	return client
}

func adminSchedulerContext(t *testing.T, method, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	request := httptest.NewRequest(method, "/api/admin/settings/scheduler", strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	return apitesting.CreateGinTestContext(method, "/api/admin/settings/scheduler", request)
}

func TestGetCrawlerSchedulerSettingsDefaultsWhenMissing(t *testing.T) {
	setupAdminSchedulerTest(t)
	c, w := adminSchedulerContext(t, http.MethodGet, "")
	GetCrawlerSchedulerSettings(c)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	body := decodeBody(t, w)
	if body["scheduled_crawl_enabled"] != true {
		t.Fatalf("expected default true, got %#v", body["scheduled_crawl_enabled"])
	}
	if body["scheduler_online"] != false || body["effective_enabled"] != false {
		t.Fatalf("unexpected offline fields: %#v", body)
	}
}

func TestUpdateCrawlerSchedulerSettingsPersistsBoolean(t *testing.T) {
	setupAdminSchedulerTest(t)

	c, w := adminSchedulerContext(t, http.MethodPut, `{"scheduled_crawl_enabled":false}`)
	UpdateCrawlerSchedulerSettings(c)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	if body["scheduled_crawl_enabled"] != false {
		t.Fatalf("expected saved false, got %#v", body["scheduled_crawl_enabled"])
	}

	c, w = adminSchedulerContext(t, http.MethodGet, "")
	GetCrawlerSchedulerSettings(c)
	body = decodeBody(t, w)
	if body["scheduled_crawl_enabled"] != false {
		t.Fatalf("expected persisted false, got %#v", body["scheduled_crawl_enabled"])
	}
}

func TestUpdateCrawlerSchedulerSettingsRejectsMissingBoolean(t *testing.T) {
	setupAdminSchedulerTest(t)
	c, w := adminSchedulerContext(t, http.MethodPut, `{}`)
	UpdateCrawlerSchedulerSettings(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}
