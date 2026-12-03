package httpapi

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

// WithCatalogDiscovery mounts public reads separately from the account and
// Run routes. All reads use the same startup-verified Catalog as the Agent.
func WithCatalogDiscovery(next http.Handler, db catalog.Reader, digest string, images fs.FS) http.Handler {
	api := catalogDiscoveryAPI{db: db, digest: digest, images: images}
	catalogRoutes := http.NewServeMux()
	catalogRoutes.HandleFunc("GET /api/v2/catalog/restaurants", api.restaurants)
	catalogRoutes.HandleFunc("GET /api/v2/catalog/restaurants/{id}", api.restaurant)
	catalogRoutes.HandleFunc("GET /api/v2/catalog/restaurants/{id}/menu", api.menu)
	catalogRoutes.HandleFunc("GET /api/v2/catalog/dishes", api.dishes)
	catalogRoutes.HandleFunc("GET /api/v2/catalog/dishes/{id}", api.dish)
	catalogRoutes.HandleFunc("GET /api/v2/catalog/dishes/{id}/image", api.image)

	mux := http.NewServeMux()
	mux.Handle("/api/v2/catalog/", catalogRoutes)
	mux.Handle("/", next)
	return mux
}

type catalogDiscoveryAPI struct {
	db     catalog.Reader
	digest string
	images fs.FS
}

func (api catalogDiscoveryAPI) restaurants(w http.ResponseWriter, r *http.Request) {
	q, err := discoveryQuery(r, "q", "area", "location", "menu_category", "open_status", "at", "cursor", "limit")
	if err != nil {
		discoveryError(w, err)
		return
	}
	at, err := discoveryTime(q)
	area, state := q.Get("area"), q.Get("open_status")
	if err != nil || !discoveryEnum(area, "on_campus", "off_campus", "unknown") ||
		!discoveryEnum(state, "open", "closed", "unknown") || state != "" && at.IsZero() {
		discoveryError(w, errDiscoveryInput)
		return
	}
	page, err := api.page(r, q)
	if err != nil {
		discoveryError(w, err)
		return
	}
	items, err := catalog.SearchDiscoveryRestaurants(r.Context(), api.db, catalog.DiscoveryRestaurantFilter{
		Keyword: q.Get("q"), Area: area, Location: q.Get("location"), MenuCategory: q.Get("menu_category"),
		OpenStatus: state, At: at,
	})
	discoveryPageResponse(w, api.digest, page, items, err, nil)
}

func (api catalogDiscoveryAPI) restaurant(w http.ResponseWriter, r *http.Request) {
	q, err := discoveryQuery(r, "at")
	if err != nil {
		discoveryError(w, err)
		return
	}
	at, err := discoveryTime(q)
	if err != nil {
		discoveryError(w, err)
		return
	}
	item, err := catalog.ReadDiscoveryRestaurant(r.Context(), api.db, r.PathValue("id"), at)
	api.respond(w, item, err)
}

func (api catalogDiscoveryAPI) menu(w http.ResponseWriter, r *http.Request) {
	q, err := discoveryQuery(r, "cursor", "limit")
	if err != nil {
		discoveryError(w, err)
		return
	}
	page, err := api.page(r, q)
	if err != nil {
		discoveryError(w, err)
		return
	}
	items, err := catalog.ReadDiscoveryMenu(r.Context(), api.db, r.PathValue("id"), api.images != nil)
	discoveryPageResponse(w, api.digest, page, items, err, api.checkImage)
}

func (api catalogDiscoveryAPI) dishes(w http.ResponseWriter, r *http.Request) {
	q, err := discoveryQuery(r, "q", "category", "cuisine", "restaurant_id", "min_price_fen", "max_price_fen", "cursor", "limit")
	if err != nil {
		discoveryError(w, err)
		return
	}
	minimum, minErr := discoveryPrice(q, "min_price_fen")
	maximum, maxErr := discoveryPrice(q, "max_price_fen")
	if minErr != nil || maxErr != nil || minimum != nil && maximum != nil && *minimum > *maximum {
		discoveryError(w, errDiscoveryInput)
		return
	}
	page, err := api.page(r, q)
	if err != nil {
		discoveryError(w, err)
		return
	}
	items, err := catalog.SearchDiscoveryDishes(r.Context(), api.db, catalog.DiscoveryDishFilter{
		Filter: catalog.Filter{RestaurantID: q.Get("restaurant_id"), Keyword: q.Get("q"),
			Category: q.Get("category"), MaxPriceFen: maximum},
		Cuisine: q.Get("cuisine"), MinPriceFen: minimum,
	}, api.images != nil)
	discoveryPageResponse(w, api.digest, page, items, err, api.checkImage)
}

func (api catalogDiscoveryAPI) dish(w http.ResponseWriter, r *http.Request) {
	if _, err := discoveryQuery(r); err != nil {
		discoveryError(w, err)
		return
	}
	item, err := catalog.ReadDiscoveryDish(r.Context(), api.db, r.PathValue("id"), api.images != nil)
	if err == nil {
		api.checkImage(&item)
	}
	api.respond(w, item, err)
}

func localCatalogPNG(id string) (string, bool) {
	if id == "" || strings.ContainsAny(id, "/\\:") || id == "." || id == ".." || !fs.ValidPath(id) {
		return "", false
	}
	return id + ".png", true
}

func (api catalogDiscoveryAPI) checkImage(dish *catalog.DiscoveryDish) {
	if dish.ImageURL == nil || *dish.ImageURL != catalog.DiscoveryDishImagePath(dish.ID) {
		return
	}
	name, valid := localCatalogPNG(dish.ID)
	if !valid || api.images == nil {
		dish.ImageURL = nil
		return
	}
	info, err := fs.Stat(api.images, name)
	if err != nil || !info.Mode().IsRegular() {
		dish.ImageURL = nil
	}
}

func (api catalogDiscoveryAPI) image(w http.ResponseWriter, r *http.Request) {
	if _, err := discoveryQuery(r); err != nil {
		discoveryError(w, err)
		return
	}
	id := r.PathValue("id")
	name, valid := localCatalogPNG(id)
	if !valid || api.images == nil {
		discoveryError(w, sql.ErrNoRows)
		return
	}
	food, err := catalog.ReadFood(r.Context(), api.db, id)
	if err != nil {
		discoveryError(w, err)
		return
	}
	if !food.Visible || food.Image.String != catalog.DiscoveryDishImagePath(id) {
		discoveryError(w, sql.ErrNoRows)
		return
	}
	file, err := api.images.Open(name)
	if err != nil {
		discoveryError(w, sql.ErrNoRows)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	content, readable := file.(io.ReadSeeker)
	if err != nil || !info.Mode().IsRegular() || !readable {
		discoveryError(w, sql.ErrNoRows)
		return
	}
	var signature [8]byte
	if _, err := io.ReadFull(content, signature[:]); err != nil || !bytes.Equal(signature[:], []byte("\x89PNG\r\n\x1a\n")) {
		discoveryError(w, sql.ErrNoRows)
		return
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		discoveryError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, info.ModTime(), content)
}

func discoveryQuery(r *http.Request, allowed ...string) (url.Values, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errDiscoveryInput
	}
	for key, values := range q {
		if len(values) != 1 || len(values[0]) > 512 || !utf8.ValidString(values[0]) || key == "" ||
			!discoveryEnum(key, allowed...) || values[0] == "" && key != "cursor" {
			return nil, errDiscoveryInput
		}
	}
	return q, nil
}

func discoveryEnum(value string, allowed ...string) bool {
	if value == "" {
		return true
	}
	for _, item := range allowed {
		if item == value {
			return true
		}
	}
	return false
}

func discoveryTime(q url.Values) (time.Time, error) {
	if !q.Has("at") {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, q.Get("at"))
	if err != nil || at.IsZero() {
		return time.Time{}, errDiscoveryInput
	}
	return at, nil
}

func discoveryPrice(q url.Values, key string) (*int64, error) {
	if !q.Has(key) {
		return nil, nil
	}
	fen, err := strconv.ParseInt(q.Get(key), 10, 64)
	if err != nil || fen < 0 {
		return nil, errDiscoveryInput
	}
	return &fen, nil
}

type discoveryPage struct {
	limit  int
	offset int
	scope  string
}

func (api catalogDiscoveryAPI) page(r *http.Request, q url.Values) (discoveryPage, error) {
	page := discoveryPage{limit: 20}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 50 {
			return page, errDiscoveryInput
		}
		page.limit = n
	}
	cursor, hasCursor := q.Get("cursor"), q.Has("cursor")
	q.Del("cursor")
	page.scope = fmt.Sprintf("%x", sha256.Sum256([]byte(api.digest+"\n"+r.URL.EscapedPath()+"\n"+q.Encode())))
	if !hasCursor {
		return page, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return page, errDiscoveryCursor
	}
	binding, offset, ok := strings.Cut(string(raw), ":")
	page.offset, err = strconv.Atoi(offset)
	if !ok || binding != page.scope || err != nil || page.offset < 1 || page.offset%page.limit != 0 {
		return page, errDiscoveryCursor
	}
	return page, nil
}

func discoveryPageResponse[T any](w http.ResponseWriter, digest string, page discoveryPage, items []T, err error, prepare func(*T)) {
	if err != nil {
		discoveryError(w, err)
		return
	}
	if page.offset != 0 && page.offset >= len(items) {
		discoveryError(w, errDiscoveryCursor)
		return
	}
	end := min(page.offset+page.limit, len(items))
	var cursor *string
	if end < len(items) {
		next := base64.RawURLEncoding.EncodeToString([]byte(page.scope + ":" + strconv.Itoa(end)))
		cursor = &next
	}
	if items == nil {
		items = []T{}
	}
	current := items[page.offset:end]
	if prepare != nil {
		for i := range current {
			prepare(&current[i])
		}
	}
	w.Header().Set("X-Catalog-SHA256", digest)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, struct {
		Items         []T     `json:"items"`
		NextCursor    *string `json:"next_cursor"`
		Total         int     `json:"total"`
		CatalogSHA256 string  `json:"catalog_sha256"`
	}{current, cursor, len(items), digest}, nil)
}

func (api catalogDiscoveryAPI) respond(w http.ResponseWriter, value any, err error) {
	if err != nil {
		discoveryError(w, err)
		return
	}
	w.Header().Set("X-Catalog-SHA256", api.digest)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, value, nil)
}

var (
	errDiscoveryInput  = errors.New("invalid catalog input")
	errDiscoveryCursor = errors.New("invalid catalog cursor")
)

func discoveryError(w http.ResponseWriter, err error) {
	status, code, message := 503, "catalog_unavailable", "Catalog currently unavailable"
	switch {
	case errors.Is(err, errDiscoveryInput):
		status, code, message = 400, "invalid_input", "Invalid Catalog query parameters"
	case errors.Is(err, errDiscoveryCursor):
		status, code, message = 400, "invalid_cursor", "Cursor does not match the current Catalog query"
	case errors.Is(err, sql.ErrNoRows):
		status, code, message = 404, "not_found", "Catalog resource not found"
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, status, struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable"`
	}{code, message, status == 503}, nil)
}
