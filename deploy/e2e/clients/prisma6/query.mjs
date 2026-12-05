import { PrismaClient } from "./generated/prisma/index.js"

const db = new PrismaClient()
try {
  const n = await db.note.create({ data: { body: "x" } })
  const [{ current_database }] = await db.$queryRaw`select current_database()`
  console.log(current_database, n.id)
} finally {
  await db.$disconnect()
}
