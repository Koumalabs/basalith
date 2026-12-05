import postgres from "postgres"

const sql = postgres(process.argv[2], { max: 1 })
try {
  const [r] = await sql`select current_database() as db`
  console.log(r.db)
} finally {
  await sql.end()
}
