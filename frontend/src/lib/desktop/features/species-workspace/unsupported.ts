import { ApiError } from '$lib/utils/api';

const HTTP_CONFLICT = 409;

/** Whether the server refused because the install still uses the legacy database. */
export function isUnsupportedDatabase(error: unknown): boolean {
  return error instanceof ApiError && error.status === HTTP_CONFLICT;
}
