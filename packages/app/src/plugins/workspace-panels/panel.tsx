import CircleAlert from "lucide-react-native/icons/circle-alert";
import { Text, View } from "react-native";
import { StyleSheet } from "react-native-unistyles";
import { definePanel } from "@/panels/panel-registry";

// Keep saved layouts readable and closable without loading code from the host.
export const pluginPanelRegistration = definePanel("plugin", {
  component: PluginPanelUnavailable,
  useDescriptor: (target) => ({
    label: target.pluginId,
    subtitle: "",
    tooltip: "This plugin panel is unavailable",
    icon: CircleAlert,
    statusBucket: null,
    titleState: "ready",
  }),
});

function PluginPanelUnavailable({
  message = "This plugin panel is unavailable.",
}: {
  message?: string;
}) {
  return (
    <View style={styles.unavailable}>
      <Text style={styles.unavailableText}>{message}</Text>
    </View>
  );
}

const styles = StyleSheet.create((theme) => ({
  body: {
    flex: 1,
    minHeight: 0,
  },
  unavailable: {
    flex: 1,
    alignItems: "center",
    justifyContent: "center",
    padding: theme.spacing[4],
    backgroundColor: theme.colors.surface0,
  },
  unavailableText: {
    color: theme.colors.foregroundMuted,
  },
}));
