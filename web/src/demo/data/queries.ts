// Normalized statements of the demo projects (pg_stat_statements), shared by
// the server status and the Health pages.
//
// They tell the story of the seed databases (seed/*.ts): the same tables and
// columns (queries.test.ts prepares each one on its seed), and write rates that
// match the rows the seeds added over the last week (queries.test.ts): shop
// takes about 27 orders a day (2,000 orders over six months, more lately,
// 2.1 lines each), blog about 16 comments a day, analytics about 600 events a
// day (20,000 events over 30 days, sent in batches every 5 minutes). Reads are many more than writes, as on a real
// site (product pages, post pages; for analytics, a wall dashboard that
// refreshes its live counter every 3 s).

// A normalized statement of a project. perHour: average calls per hour over
// a day; meanMs: usual time; slowMs: time since the slowdown of its project
// (absent: unchanged).
export type DemoQuery = {
  database: string;
  queryId: string;
  query: string;
  perHour: number;
  meanMs: number;
  slowMs?: number;
  rowsPerCall: number;
  cacheHit: number;
};

export const queryCatalog: DemoQuery[] = [
  { database: "shop", queryId: "-3872104465150722331", query: "SELECT p.id, p.name, p.price_cents, p.stock FROM products p WHERE p.id = $1", perHour: 2400, meanMs: 0.21, rowsPerCall: 1, cacheHit: 0.999 },
  { database: "shop", queryId: "5519840062732019857", query: "SELECT o.id, o.status, o.total_cents, o.placed_at FROM orders o WHERE o.customer_id = $1 ORDER BY o.placed_at DESC LIMIT $2", perHour: 90, meanMs: 1.9, rowsPerCall: 3.3, cacheHit: 0.993 },
  { database: "shop", queryId: "1290388147563201214", query: "SELECT c.id, c.email, c.full_name FROM customers c WHERE c.email = $1", perHour: 40, meanMs: 0.32, rowsPerCall: 0.97, cacheHit: 0.998 },
  { database: "shop", queryId: "-8417650331972940466", query: "INSERT INTO order_items (order_id, line, product_id, quantity, unit_price_cents) VALUES ($1, $2, $3, $4, $5)", perHour: 2.5, meanMs: 0.61, rowsPerCall: 1, cacheHit: 0.996 },
  { database: "shop", queryId: "7745183920447125300", query: "UPDATE products SET stock = stock - $1 WHERE id = $2 AND stock >= $1", perHour: 2.5, meanMs: 0.48, rowsPerCall: 1, cacheHit: 0.999 },
  { database: "shop", queryId: "-1150692837465512908", query: "INSERT INTO orders (customer_id, status, total_cents) VALUES ($1, $2, $3) RETURNING id", perHour: 1.1, meanMs: 0.88, rowsPerCall: 1, cacheHit: 0.997 },
  { database: "shop", queryId: "2934750118264409173", query: "SELECT date_trunc($1, o.placed_at) AS day, sum(o.total_cents) AS revenue FROM orders o WHERE o.placed_at >= $2 GROUP BY 1 ORDER BY 1", perHour: 12, meanMs: 48, rowsPerCall: 30, cacheHit: 0.962 },
  { database: "blog", queryId: "4401826637109284551", query: "SELECT p.title, p.body, a.name FROM posts p JOIN authors a ON a.id = p.author_id WHERE p.slug = $1", perHour: 4200, meanMs: 0.74, rowsPerCall: 1, cacheHit: 0.998 },
  { database: "blog", queryId: "-6620019384756120034", query: "SELECT id, author_name, body, created_at FROM comments WHERE post_id = $1 ORDER BY created_at", perHour: 3900, meanMs: 0.92, rowsPerCall: 6.2, cacheHit: 0.997 },
  { database: "blog", queryId: "8810234759912360417", query: "SELECT id, title, slug, published_at FROM posts WHERE published_at IS NOT NULL ORDER BY published_at DESC LIMIT $1", perHour: 3100, meanMs: 1.1, rowsPerCall: 20, cacheHit: 0.999 },
  { database: "blog", queryId: "-2287461190356672815", query: "INSERT INTO comments (post_id, author_name, body) VALUES ($1, $2, $3) RETURNING id", perHour: 0.7, meanMs: 1.4, rowsPerCall: 1, cacheHit: 0.995 },
  { database: "analytics", queryId: "6093318845021774129", query: "INSERT INTO events (occurred_at, name, user_id, session_id, path, properties) SELECT * FROM unnest($1::timestamptz[], $2::text[], $3::bigint[], $4::uuid[], $5::text[], $6::jsonb[])", perHour: 12, meanMs: 1.3, rowsPerCall: 2.1, cacheHit: 0.994 },
  { database: "analytics", queryId: "-4723990165120384467", query: "SELECT name, count(*) FROM events WHERE occurred_at >= $1 GROUP BY name ORDER BY count(*) DESC", perHour: 60, meanMs: 310, slowMs: 2380, rowsPerCall: 6, cacheHit: 0.71 },
  { database: "analytics", queryId: "3378120956643310982", query: "SELECT path AS page, count(DISTINCT session_id) AS visitors FROM events WHERE name = $1 AND occurred_at >= $2 GROUP BY 1 ORDER BY 2 DESC LIMIT $3", perHour: 30, meanMs: 640, slowMs: 870, rowsPerCall: 8, cacheHit: 0.78 },
  { database: "analytics", queryId: "-907364128856627110", query: "SELECT count(*) FROM events WHERE occurred_at >= now() - $1::interval", perHour: 1200, meanMs: 9, slowMs: 12, rowsPerCall: 1, cacheHit: 0.83 },
];

export const queriesOf = (name: string) => queryCatalog.filter((q) => q.database === name);
