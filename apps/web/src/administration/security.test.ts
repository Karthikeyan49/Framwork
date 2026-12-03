import { expect, it, vi } from "vitest";
import { administrationClient } from "../api/administration";
import { previewClient } from "../api/preview";

const tenant = "11111111-1111-4111-8111-111111111111";
const id = "22222222-2222-4222-8222-222222222222";

it.each(["administration", "command"])("returns a %s write's 429 without a retry", async (kind) => {
  const transport = vi.fn<typeof fetch>().mockResolvedValueOnce(new Response(null, {
    status: 429,
    headers: { "Retry-After": "1" },
  }));
  const write = kind === "administration"
    ? administrationClient("/api", "fixture", tenant, transport).saveTeam({ id, name: "Team", parent_id: "" }, 1)
    : previewClient("/api", "fixture", tenant, "app.contacts", 1, transport)
      .command("entity.contact", "create", { "field.contact.name": "Fixture" }, undefined, undefined, id);
  await expect(write).rejects.toMatchObject({ status: 429 });
  expect(transport).toHaveBeenCalledTimes(1);
  expect(transport.mock.calls[0][1]?.method).toBe("POST");
});
