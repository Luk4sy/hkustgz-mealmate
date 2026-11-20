SELECT f.id, f.name, r.id, r.name, f.active, r.active, f.review_hold,
       r.location, f.category, f.image_url, f.variants_json, f.tags_json, f.sources_json, r.sources_json, r.hours_json, r.closed_weekdays_json
FROM food AS f
JOIN restaurant AS r ON r.id = f.restaurant_id
