import { z } from "zod";

export const DismissedCalloutKeysSchema = z.array(z.string());
