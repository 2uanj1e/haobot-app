import { api, type AssistantSettings, type ClassifierSettings, type Contact, type YellowPages } from "./api";

// What several parts of the page read, each asked for in one way.
export const assistantQuery = { queryKey: ["assistant"], queryFn: () => api.get<AssistantSettings>("/api/settings/assistant") };
export const classifierQuery = { queryKey: ["classifier"], queryFn: () => api.get<ClassifierSettings>("/api/settings/classifier") };
export const contactsQuery = { queryKey: ["contacts"], queryFn: () => api.get<{ items: Contact[] }>("/api/contacts") };
export const yellowPagesQuery = { queryKey: ["yellowpages"], queryFn: () => api.get<YellowPages>("/api/yellowpages") };
