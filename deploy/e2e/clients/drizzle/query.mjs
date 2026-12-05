import { drizzle } from "drizzle-orm/node-postgres"
import { sql } from "drizzle-orm"

const db = drizzle(process.env.DATABASE_URL)
try {
  await db.execute(sql`insert into "Note" (body) values ('x')`)
  const r = await db.execute(sql`select current_database() as db`)
  console.log(r.rows[0].db)
} finally {
  await db.$client.end()
}
