import { reactive } from "vue";
import {
  apiErrorMessage,
  listCatalog,
  listCatalogCategories,
  type CatalogApp,
  type CatalogCategory,
  type CatalogDiagnostics,
  type CatalogSignature,
} from "@/api/client";

/**
 * 应用中心状态：只承载内置 Docker 应用目录（25 个）。用户在应用中心新建的
 * 自定义 Docker 应用会直接部署到系统，作为实例出现在桌面 / 我的应用，不会
 * 进入本列表。
 */
export const catalogState = reactive({
  apps: [] as CatalogApp[],
  count: 0,
  catalogVersion: "",
  signature: null as CatalogSignature | null,
  diagnostics: null as CatalogDiagnostics | null,
  /** 目录不可用时的明确诊断信息（为空表示正常）。 */
  unavailable: "",
  categories: [] as CatalogCategory[],
  loading: false,
  error: "",
});

export interface CatalogQuery {
  category?: string;
  status?: string;
}

export async function refreshCatalog(params: CatalogQuery = {}): Promise<void> {
  catalogState.loading = true;
  catalogState.error = "";
  catalogState.unavailable = "";
  try {
    const response = await listCatalog(params);
    // The API applies category/status filters, so the total (empty store or a
    // filter that matches nothing) must come from diagnostics + signature, not
    // from the filtered count, otherwise an empty filter looks like a broken
    // catalog.
    const filtered = Boolean(params.category || params.status);
    catalogState.apps = response.apps ?? [];
    catalogState.count = filtered ? -1 : (response.count ?? response.apps?.length ?? 0);
    catalogState.catalogVersion = response.catalogVersion;
    catalogState.signature = response.signature ?? null;
    catalogState.diagnostics = response.diagnostics ?? null;
  } catch (error) {
    // E_CATALOG_UNAVAILABLE 携带后端探测过的路径，用于给出可执行的诊断。
    const details = (error as { details?: { searchPaths?: unknown; dir?: unknown } })?.details;
    const searchPaths = Array.isArray(details?.searchPaths) ? (details?.searchPaths as string[]) : [];
    catalogState.diagnostics = {
      dir: typeof details?.dir === "string" ? (details.dir as string) : "",
      searchPaths,
      error: apiErrorMessage(error),
    };
    if ((error as { code?: string })?.code === "E_CATALOG_UNAVAILABLE") {
      catalogState.unavailable = apiErrorMessage(error);
      catalogState.apps = [];
      catalogState.count = 0;
      return;
    }
    catalogState.error = apiErrorMessage(error);
    throw error;
  } finally {
    catalogState.loading = false;
  }
}

/**
 * 分类元数据来自后端 GET /catalog/categories（含中英文名称与数量），
 * 失败时回退到前端静态映射，保证筛选器始终可用。
 */
export async function refreshCatalogCategories(): Promise<void> {
  try {
    const categories = await listCatalogCategories();
    if (categories.length) catalogState.categories = categories;
  } catch {
    // 非致命：界面会使用本地映射。
  }
}

export function resetCatalogState(): void {
  catalogState.apps = [];
  catalogState.count = 0;
  catalogState.catalogVersion = "";
  catalogState.signature = null;
  catalogState.diagnostics = null;
  catalogState.unavailable = "";
  catalogState.categories = [];
  catalogState.error = "";
}
