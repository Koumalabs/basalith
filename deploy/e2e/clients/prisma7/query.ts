import { PrismaClient } from "./generated/prisma/client"
import { PrismaPg } from "@prisma/adapter-pg"

const db = new PrismaClient({ adapter: new PrismaPg({ connectionString: process.env.DATABASE_URL }) })
try {
  const n = await db.note.create({ data: { body: "x" } })
  const [{ current_database }] = await db.$queryRaw<{ current_database: string }[]>`select current_database()`
  console.log(current_database, n.id)
} finally {
  await db.$disconnect()
}
