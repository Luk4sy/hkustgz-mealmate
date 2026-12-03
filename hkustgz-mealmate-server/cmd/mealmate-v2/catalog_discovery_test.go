package main

import (
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

const discoveryFixture = `
UPDATE restaurant SET location='港科广校园内C6栋1楼',
 hours_json='[{"weekdays":[1,2,3,4,5,6,7],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]'
 WHERE id='r1';
INSERT INTO restaurant(id,code,name,location) VALUES
 ('r2','r2','外校餐厅','港科广校园外天悦'),
 ('r3','r3','宿舍食堂','港科广校园宿舍B3栋'),
 ('r4','r4','地址待核实餐厅','南沙临时站点');
UPDATE food SET category='饭类', image_url='/api/v2/catalog/dishes/f1/image', aliases_json='["黄金饭"]' WHERE id='f1';
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,image_url) VALUES
 ('f2','f2','r2','测试餐','粉类',0,NULL),
 ('f3','f3','r1','不公开菜','饭类',1,'https://example.test/held.png'),
 ('f4','f4','r1','参考价套餐','套餐',0,'商品图在小程序中可见，未导出');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis,active) VALUES
 ('f1:zero','f1','免费试吃',1,0,'listed',1),
 ('f1:large','f1','大份',2,1800,'listed',1),
 ('f1:retired','f1','旧规格',3,100,'listed',0),
 ('f2:unknown','f2',NULL,0,NULL,NULL,1),
 ('f3:base','f3',NULL,0,900,'listed',1),
 ('f4:from','f4',NULL,0,800,'starting_at',1);
CREATE TABLE food_menu_labels (food_id TEXT NOT NULL PRIMARY KEY, cuisine TEXT, ingredients TEXT, spice_level TEXT);
INSERT INTO food_menu_labels VALUES ('f1','粤菜','米饭、鸡肉','不辣');
UPDATE seed_manifest SET target_counts_json='{"restaurants":4,"foods":4,"variants":7,"review_hold":1}';
`

func TestCatalogDiscoveryHTTP(t *testing.T) {
	server, service, catalogPath, digest := startDiscoveryFixture(t, "")
	const restaurants = "/api/v2/catalog/restaurants"
	const dishes = "/api/v2/catalog/dishes"
	get := func(path string, status int) map[string]any {
		t.Helper()
		resp, err := server.Client().Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("%s = %d %s, want %d", path, resp.StatusCode, raw, status)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("%s invalid JSON: %s: %v", path, raw, err)
		}
		return decoded
	}
	if got := get("/api/v2/conversations", 401)["code"]; got != "unauthorized" {
		t.Fatalf("Run auth changed: %v", got)
	}
	first := get(restaurants+"?limit=2", 200)
	if first["total"] != float64(4) || first["catalog_sha256"] != digest || len(first["items"].([]any)) != 2 {
		t.Fatalf("restaurant first page: %v", first)
	}
	cursor, _ := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("restaurant page missing cursor")
	}
	second := get(restaurants+"?limit=2&cursor="+url.QueryEscape(cursor), 200)
	found := make(map[string]bool)
	for _, page := range []map[string]any{first, second} {
		for _, raw := range page["items"].([]any) {
			id := raw.(map[string]any)["restaurant_id"].(string)
			if found[id] {
				t.Fatalf("duplicate restaurant across pages: %s", id)
			}
			found[id] = true
		}
	}
	if len(found) != 4 || second["next_cursor"] != nil {
		t.Fatalf("restaurant final page: %v", second)
	}
	if got := get(restaurants+"?area=on_campus", 200)["total"]; got != float64(2) {
		t.Fatalf("on campus including dorms: %v", got)
	}
	if got := get(restaurants+"?area=unknown", 200)["total"]; got != float64(1) {
		t.Fatalf("unknown area: %v", got)
	}
	if got := get(restaurants+"?q="+url.QueryEscape("宿舍"), 200)["total"]; got != float64(1) {
		t.Fatalf("restaurant keyword: %v", got)
	}
	if got := get(restaurants+"?menu_category="+url.QueryEscape("粉类"), 200)["total"]; got != float64(1) {
		t.Fatalf("menu category: %v", got)
	}
	at := url.QueryEscape("2026-12-03T12:00:00+08:00")
	if got := get(restaurants+"?open_status=open&at="+at, 200)["total"]; got != float64(1) {
		t.Fatalf("known schedule: %v", got)
	}
	if got := get(restaurants+"/r1?at="+at, 200)["hours_state"]; got != "open" {
		t.Fatalf("restaurant detail schedule: %v", got)
	}
	if got := get(restaurants+"?open_status=unknown&at="+at, 200)["total"]; got != float64(3) {
		t.Fatalf("unknown schedule: %v", got)
	}
	get(restaurants+"?open_status=open", 400)
	get(restaurants+"?open_status=", 400)
	get(restaurants+"?area=", 400)
	if got := get(restaurants+"?limit=2&area=on_campus&cursor="+url.QueryEscape(cursor), 400)["code"]; got != "invalid_cursor" {
		t.Fatalf("changed cursor scope: %v", got)
	}
	if got := get(restaurants+"?q=nonexistent-restaurant", 200); got["total"] != float64(0) || len(got["items"].([]any)) != 0 || got["next_cursor"] != nil {
		t.Fatalf("restaurant empty result: %v", got)
	}
	if got := get(restaurants+"/r4/menu", 200)["total"]; got != float64(0) {
		t.Fatalf("valid restaurant empty menu: %v", got)
	}
	get(restaurants+"/missing/menu", 404)
	menu := get(restaurants+"/r1/menu?limit=1", 200)
	if menu["total"] != float64(2) || menu["next_cursor"] == nil {
		t.Fatalf("food pagination or held-item protection: %v", menu)
	}
	menuLast := get(restaurants+"/r1/menu?limit=1&cursor="+url.QueryEscape(menu["next_cursor"].(string)), 200)
	firstMenuFood := menu["items"].([]any)[0].(map[string]any)["food_id"]
	lastMenuFood := menuLast["items"].([]any)[0].(map[string]any)["food_id"]
	if firstMenuFood == lastMenuFood || menuLast["next_cursor"] != nil {
		t.Fatalf("menu skipped/duplicated a food: %v; %v", menu, menuLast)
	}

	matches := get(dishes+"?q="+url.QueryEscape("测试餐"), 200)
	if matches["total"] != float64(2) {
		t.Fatalf("same-name foods across two restaurants: %v", matches)
	}
	get(dishes+"?restaurant_id=", 400)
	if got := get(dishes+"?restaurant_id=%20r1%20", 200)["total"]; got != float64(0) {
		t.Fatalf("raw opaque restaurant ID must stay exact: %v", got)
	}
	foodMatch := get(dishes+"?restaurant_id=r1&q="+url.QueryEscape("黄金饭")+"&max_price_fen=1500", 200)
	items := foodMatch["items"].([]any)
	if foodMatch["total"] != float64(1) || len(items) != 1 ||
		len(items[0].(map[string]any)["variants"].([]any)) != 2 {
		t.Fatalf("keyword alias, bound restaurant, and inclusive budget: %v", foodMatch)
	}
	if got := get(dishes+"?min_price_fen=1&max_price_fen=1000", 200)["total"]; got != float64(0) {
		t.Fatalf("cannot treat starting price as listed: %v", got)
	}
	if got := get(dishes+"?max_price_fen=0", 200)["total"]; got != float64(1) {
		t.Fatalf("explicit zero price: %v", got)
	}
	if got := get(dishes+"?cuisine="+url.QueryEscape("粤菜"), 200)["total"]; got != float64(1) {
		t.Fatalf("recorded cuisine filter: %v", got)
	}
	dish := get(dishes+"/f1", 200)
	if dish["food_id"] != "f1" || dish["restaurant_id"] != "r1" ||
		len(dish["variants"].([]any)) != 3 || dish["image_url"] != nil {
		t.Fatalf("exact detail, active specs and unconfigured image root: %v", dish)
	}
	records := dish["menu_labels"].(map[string]any)
	if records["ingredients"].(map[string]any)["value"] != "米饭、鸡肉" || records["spice_level"].(map[string]any)["value"] != "不辣" {
		t.Fatalf("detail labels: %v", records)
	}
	withoutImage := get(dishes+"/f2", 200)
	if withoutImage["image_url"] != nil || withoutImage["price_fen"] != nil ||
		withoutImage["menu_labels"].(map[string]any)["cuisine"].(map[string]any)["status"] != "unknown" {
		t.Fatalf("missing price/image/labels: %v", withoutImage)
	}
	if got := get(dishes+"/f4", 200)["image_url"]; got != nil {
		t.Fatalf("collector marker became an image: %v", got)
	}
	get(dishes+"/f3", 404)
	get(dishes+"/nonexistent", 404)
	get(dishes+"?limit=0", 400)
	get(dishes+"?min_price_fen=100&max_price_fen=99", 400)
	get(dishes+"?cursor=not-a-cursor", 400)
	get(dishes+"?q=%FF", 400)
	for _, table := range []string{"v2_run", "v2_model", "v2_catalog_observation"} {
		var count int
		if err := service.runtimeDB.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("GET mutated Runtime %s rows=%d: %v", table, count, err)
		}
	}
	if bootstrapSHA(t, catalogPath) != digest {
		t.Fatal("public GET modified published Catalog bytes")
	}
}

func TestCatalogDiscoveryLocalPNG(t *testing.T) {
	root := t.TempDir()
	file, err := os.Create(filepath.Join(root, "f1.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	// A file existing in the directory is insufficient without Catalog authorization.
	if err := os.Link(filepath.Join(root, "f1.png"), filepath.Join(root, "f2.png")); err != nil {
		t.Fatal(err)
	}
	server, _, _, _ := startDiscoveryFixture(t, root)
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/v2/catalog/dishes/f1", 200},
		{"/api/v2/catalog/dishes/f1/image", 200},
		{"/api/v2/catalog/dishes/f2/image", 404},
		{"/api/v2/catalog/dishes/f3/image", 404},
		{"/api/v2/catalog/dishes/f1%2F..%2Ff2/image", 404},
	} {
		res, err := server.Client().Get(server.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != tc.code {
			t.Fatalf("%s = %d %s %v", tc.path, res.StatusCode, raw, err)
		}
		if tc.path == "/api/v2/catalog/dishes/f1" && !strings.Contains(string(raw), `"image_url":"/api/v2/catalog/dishes/f1/image"`) {
			t.Fatalf("local photo link not projected: %s", raw)
		}
		if tc.path == "/api/v2/catalog/dishes/f1/image" && (res.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(string(raw), "\x89PNG")) {
			t.Fatalf("invalid image response: %v %q", res.Header, raw)
		}
	}
}

func startDiscoveryFixture(t *testing.T, imageRoot string) (*httptest.Server, *developmentService, string, string) {
	t.Helper()
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "discovery.sqlite")
	createBootstrapCatalog(t, catalogPath, discoveryFixture)
	digest := bootstrapSHA(t, catalogPath)
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", filepath.Join(dir, "runtime.sqlite"),
		"-provider", "http://127.0.0.1:1/v1"}, catalogPath, digest)
	if imageRoot != "" {
		args = append(args, "-catalog-images", imageRoot)
	}
	service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model {
		return &catalogTestModel{requests: make(chan catalogModelRequest)}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(service.server.Handler)
	t.Cleanup(server.Close)
	return server, service, catalogPath, digest
}
