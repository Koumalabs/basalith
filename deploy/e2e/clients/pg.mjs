import pg from "pg"

const c = new pg.Client({ connectionString: process.argv[2] })
await c.connect()
const r = await c.query("select current_database() as db")
console.log(r.rows[0].db)
await c.end()
