import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { SearchField } from "@/widgets/search-field";
import { selectFileFilterQuery, useFileFilterStore } from "./store";

export function FileFilterField({ stateKey }: { stateKey: string }) {
  const { t } = useTranslation();
  const query = useFileFilterStore((state) => selectFileFilterQuery(state, stateKey));
  const setQuery = useFileFilterStore((state) => state.setQuery);
  const handleChangeText = useCallback(
    (value: string) => {
      setQuery(stateKey, value);
    },
    [setQuery, stateKey],
  );

  return (
    <div className="px-2 py-1.5">
      <SearchField
        value={query}
        onChangeText={handleChangeText}
        placeholder={t("workspace.fileExplorer.filter.placeholder")}
        clearAccessibilityLabel={t("workspace.fileExplorer.filter.clear")}
        size="sm"
        clearOnEscape
        testID="files-filter-input"
        clearTestID="files-filter-clear"
      />
    </div>
  );
}
