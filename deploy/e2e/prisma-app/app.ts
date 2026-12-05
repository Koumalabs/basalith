// Copy of the "Prisma 7" tab: the app goes through DATABASE_URL (pooler, transaction mode).
import { PrismaClient } from "./generated/prisma/client"
import { PrismaPg } from "@prisma/adapter-pg"

const db = new PrismaClient({
  adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }),
})

// Several queries, including a transaction and parallel queries: in
// transaction mode, each one can land on another server connection.
const created = await db.note.create({ data: { body: "bonjour depuis Prisma " + new Date().toISOString() } })
await db.$transaction([db.note.count(), db.note.findMany({ take: 1 })])
const counts = await Promise.all(Array.from({ length: 20 }, () => db.note.count()))
const [{ current_database }] = await db.$queryRaw<{ current_database: string }[]>`select current_database()`
console.log(JSON.stringify({ created: created.id, count: counts[0], parallel: counts.length, database: current_database }))
await db.$disconnect()
