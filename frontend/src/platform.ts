import { request } from "./api";
import { hasBackend } from "./config";

export type Me = { name: string; menus: string[]; perms: string[]; all: boolean };

const local: Me = { name: "", menus: [], perms: [], all: true };

export async function getMe(strict = false): Promise<Me> {
  if (!hasBackend) return local;
  try {
    const me = await request<Me>("/api/tts/me");
    return { ...me, menus: me.menus ?? [], perms: me.perms ?? [] };
  } catch (error) {
    if (strict) throw error;
    return local;
  }
}

export function can(me: Me, perm: string) {
  return me.all || me.perms.includes(perm);
}
