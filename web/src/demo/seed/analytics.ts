// Seed of the analytics database: one wide table of product events over the
// last 30 days, with a jsonb column of properties.
export const analyticsSeed = `
SELECT setseed(0.9090);

CREATE TABLE events (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  occurred_at timestamptz NOT NULL,
  name text NOT NULL,
  user_id bigint,
  session_id uuid NOT NULL,
  path text NOT NULL,
  properties jsonb NOT NULL DEFAULT '{}'
);
COMMENT ON TABLE events IS 'Events sent by the web and mobile apps.';
COMMENT ON COLUMN events.user_id IS 'Null until the visitor signs in.';

WITH s AS (
  SELECT g AS session,
         md5('session-' || g::text || random()::text)::uuid AS session_id,
         CASE WHEN random() < 0.6 THEN 1 + floor(random() * 3000)::int END AS user_id,
         power(random(), 0.9) * 30 AS days_ago,
         (ARRAY['desktop','desktop','mobile','mobile','mobile','tablet'])[1 + floor(random() * 6)::int] AS device,
         (ARRAY['Chrome','Chrome','Safari','Safari','Firefox','Edge'])[1 + floor(random() * 6)::int] AS browser,
         (ARRAY['google','direct','direct','newsletter','twitter','github','hacker_news'])[1 + floor(random() * 7)::int] AS referrer,
         (ARRAY['US','GB','DE','FR','CA','IN','BR','AU','NL','JP'])[1 + floor(random() * 10)::int] AS country,
         4 + floor(power(random(), 2) * 16)::int AS n
    FROM generate_series(1, 2270) g
), e AS (
  SELECT s.*, k,
         s.days_ago * 86400 - k * (20 + floor(random() * 90)) AS secs_ago,
         random() AS r,
         random() AS r2
    FROM s, generate_series(1, s.n) k
), ev AS (
  SELECT e.*,
         CASE WHEN k = 1 THEN 'page_view'
              WHEN r < 0.55 THEN 'page_view'
              WHEN r < 0.75 THEN 'click'
              WHEN r < 0.85 THEN 'search'
              WHEN r < 0.93 THEN 'add_to_cart'
              WHEN r < 0.97 THEN 'purchase'
              ELSE 'signup' END AS name
    FROM e
)
INSERT INTO events (occurred_at, name, user_id, session_id, path, properties)
SELECT now() - make_interval(secs => greatest(secs_ago, 30)),
       name, user_id, session_id,
       CASE name
         WHEN 'search' THEN '/search'
         WHEN 'add_to_cart' THEN '/products/' || (1 + floor(r2 * 120)::int)::text
         WHEN 'purchase' THEN '/checkout/complete'
         WHEN 'signup' THEN '/signup'
         ELSE (ARRAY['/','/pricing','/docs','/blog','/products','/docs/getting-started','/changelog','/about'])[1 + floor(r2 * 8)::int] END,
       jsonb_build_object('device', device, 'browser', browser, 'referrer', referrer, 'country', country)
         || CASE name
              WHEN 'search' THEN jsonb_build_object('query', (ARRAY['backup','pricing','migrate','pool size','ssl','restore'])[1 + floor(r2 * 6)::int],
                                                    'results', floor(r2 * 40)::int)
              WHEN 'click' THEN jsonb_build_object('target', (ARRAY['nav.docs','hero.cta','footer.github','pricing.plan','banner.close'])[1 + floor(r2 * 5)::int])
              WHEN 'add_to_cart' THEN jsonb_build_object('product_id', 1 + floor(r2 * 120)::int, 'quantity', 1 + floor(power(r2, 3) * 3)::int)
              WHEN 'purchase' THEN jsonb_build_object('amount_cents', 900 + floor(r2 * 30000)::int, 'currency', 'USD', 'items', 1 + floor(r2 * 4)::int)
              ELSE '{}'::jsonb END
  FROM ev
 ORDER BY 1, session, k;

CREATE INDEX events_occurred_at_idx ON events (occurred_at);
CREATE INDEX events_name_occurred_at_idx ON events (name, occurred_at);
CREATE INDEX events_properties_idx ON events USING gin (properties jsonb_path_ops);
`;
