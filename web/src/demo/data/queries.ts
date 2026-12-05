// Normalized statements of the demo projects (pg_stat_statements), shared by
// the server status and the Health pages.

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
  { database: "shop", queryId: "-3872104465150722331", query: "SELECT p.id, p.name, p.price_cents, p.stock FROM products p WHERE p.id = $1", perHour: 21000, meanMs: 0.21, rowsPerCall: 1, cacheHit: 0.999 },
  { database: "shop", queryId: "5519840062732019857", query: "SELECT o.id, o.status, o.total_cents, o.created_at FROM orders o WHERE o.customer_id = $1 ORDER BY o.created_at DESC LIMIT $2", perHour: 5200, meanMs: 1.9, rowsPerCall: 8.4, cacheHit: 0.993 },
  { database: "shop", queryId: "1290388147563201214", query: "SELECT c.id, c.email, c.name FROM customers c WHERE c.email = $1", perHour: 1400, meanMs: 0.32, rowsPerCall: 0.97, cacheHit: 0.998 },
  { database: "shop", queryId: "-8417650331972940466", query: "INSERT INTO order_items (order_id, product_id, quantity, unit_price_cents) VALUES ($1, $2, $3, $4)", perHour: 910, meanMs: 0.61, rowsPerCall: 1, cacheHit: 0.996 },
  { database: "shop", queryId: "7745183920447125300", query: "UPDATE products SET stock = stock - $1 WHERE id = $2 AND stock >= $1", perHour: 910, meanMs: 0.48, rowsPerCall: 1, cacheHit: 0.999 },
  { database: "shop", queryId: "-1150692837465512908", query: "INSERT INTO orders (customer_id, status, total_cents) VALUES ($1, $2, $3) RETURNING id", perHour: 380, meanMs: 0.88, rowsPerCall: 1, cacheHit: 0.997 },
  { database: "shop", queryId: "2934750118264409173", query: "SELECT date_trunc($1, o.created_at) AS day, sum(o.total_cents) AS revenue FROM orders o WHERE o.created_at >= $2 GROUP BY 1 ORDER BY 1", perHour: 12, meanMs: 48, rowsPerCall: 30, cacheHit: 0.962 },
  { database: "blog", queryId: "4401826637109284551", query: "SELECT p.title, p.body, a.name FROM posts p JOIN authors a ON a.id = p.author_id WHERE p.slug = $1", perHour: 4200, meanMs: 0.74, rowsPerCall: 1, cacheHit: 0.998 },
  { database: "blog", queryId: "-6620019384756120034", query: "SELECT id, author_name, body, created_at FROM comments WHERE post_id = $1 ORDER BY created_at", perHour: 3900, meanMs: 0.92, rowsPerCall: 6.2, cacheHit: 0.997 },
  { database: "blog", queryId: "8810234759912360417", query: "SELECT id, title, slug, published_at FROM posts WHERE published_at IS NOT NULL ORDER BY published_at DESC LIMIT $1", perHour: 3100, meanMs: 1.1, rowsPerCall: 20, cacheHit: 0.999 },
  { database: "blog", queryId: "-2287461190356672815", query: "INSERT INTO comments (post_id, author_name, body) VALUES ($1, $2, $3) RETURNING id", perHour: 40, meanMs: 1.4, rowsPerCall: 1, cacheHit: 0.995 },
  { database: "analytics", queryId: "6093318845021774129", query: "INSERT INTO events (name, session_id, properties, created_at) SELECT * FROM unnest($1::text[], $2::uuid[], $3::jsonb[], $4::timestamptz[])", perHour: 900, meanMs: 4.1, rowsPerCall: 33, cacheHit: 0.994 },
  { database: "analytics", queryId: "-4723990165120384467", query: "SELECT name, count(*) FROM events WHERE created_at >= $1 GROUP BY name ORDER BY count(*) DESC", perHour: 60, meanMs: 310, slowMs: 2380, rowsPerCall: 14, cacheHit: 0.71 },
  { database: "analytics", queryId: "3378120956643310982", query: "SELECT properties->>$1 AS page, count(DISTINCT session_id) AS visitors FROM events WHERE name = $2 AND created_at >= $3 GROUP BY 1 ORDER BY 2 DESC LIMIT $4", perHour: 30, meanMs: 640, slowMs: 870, rowsPerCall: 25, cacheHit: 0.78 },
  { database: "analytics", queryId: "-907364128856627110", query: "SELECT count(*) FROM events WHERE created_at >= now() - $1::interval", perHour: 120, meanMs: 62, slowMs: 95, rowsPerCall: 1, cacheHit: 0.83 },
];

export const queriesOf = (name: string) => queryCatalog.filter((q) => q.database === name);
