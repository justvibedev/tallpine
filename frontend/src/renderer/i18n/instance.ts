import { createInstance, type i18n } from "i18next";
import { initReactI18next } from "react-i18next";
import { PRODUCT_NAME } from "../../shared/brand";
import { enMessages } from "./messages";

/** The only UI language. The app is English only (see AGENTS.md, i18n). */
export const APP_LANGUAGE = "en";

type Catalog = Record<string, string | string[]>;

function initializeI18n(instance: i18n, catalog: Catalog): i18n {
	void instance.init({
		lng: APP_LANGUAGE,
		fallbackLng: APP_LANGUAGE,
		supportedLngs: [APP_LANGUAGE],
		load: "currentOnly",
		resources: { [APP_LANGUAGE]: { translation: catalog } },
		defaultNS: "translation",
		keySeparator: false,
		nsSeparator: false,
		returnNull: false,
		initAsync: false,
		interpolation: { escapeValue: false, defaultVariables: { brand: PRODUCT_NAME } },
	});
	return instance;
}

/** Create an isolated, synchronously initialized instance for unit tests. */
export function createAppI18n(catalog: Catalog = enMessages): i18n {
	return initializeI18n(createInstance(), catalog);
}

export const appI18n = initializeI18n(createInstance().use(initReactI18next), enMessages);
