SELECT f.id, f.name, r.id, r.name, f.active, r.active, f.review_hold,
       f.variants_json, f.sources_json, r.sources_json
FROM food AS f
JOIN restaurant AS r ON r.id = f.restaurant_id
WHERE f.id = ?
