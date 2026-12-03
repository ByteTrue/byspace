import { SettingsCard } from "@/components/settings";

/** A card holding one muted line, where a provider list or page has nothing to show yet. */
export function ProviderNotice({ message, testID }: { message: string; testID?: string }) {
  return (
    <SettingsCard testID={testID}>
      <div className="flex items-center justify-center p-4">
        <span className="text-sm text-muted-foreground">{message}</span>
      </div>
    </SettingsCard>
  );
}
