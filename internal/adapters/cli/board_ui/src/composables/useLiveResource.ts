import {
  computed,
  getCurrentInstance,
  getCurrentScope,
  onMounted,
  onScopeDispose,
  onUnmounted,
  ref,
  shallowRef,
  type ComputedRef,
} from "vue";
import {
  BOARD_RESOURCE_PATH,
  EVENTS_RESOURCE_PATH,
  createLiveController,
  decodeExpectedIssue,
  issueResourcePath,
  resourceConfigFromBootstrap,
  type LiveControllerOptions,
  type LiveResourceStatus,
} from "./liveController";

export {
  BOARD_RESOURCE_PATH,
  EVENTS_RESOURCE_PATH,
  createLiveController,
  decodeExpectedIssue,
  issueResourcePath,
  resourceConfigFromBootstrap,
  type LiveControllerOptions,
  type LiveResourceStatus,
};

export interface UseLiveResourceReturn<T> {
  data: ComputedRef<T>;
  status: ComputedRef<LiveResourceStatus>;
  lastSuccess: ComputedRef<Date | null>;
  refresh: () => Promise<void>;
  dispose: () => void;
}

export function useLiveResource<T>(
  options: LiveControllerOptions<T>,
): UseLiveResourceReturn<T> {
  const hasInstance = getCurrentInstance() !== null;
  const controller = createLiveController({
    ...options,
    autoStart: hasInstance ? false : (options.autoStart ?? true),
  });

  const dataRef = shallowRef<T>(controller.data);
  const statusRef = ref<LiveResourceStatus>(controller.status);
  const lastSuccessRef = ref<Date | null>(controller.lastSuccess);

  controller.subscribe((snap) => {
    dataRef.value = snap.data;
    statusRef.value = snap.status;
    lastSuccessRef.value = snap.lastSuccess;
  });

  if (hasInstance) {
    onMounted(() => {
      if (options.autoStart !== false) {
        controller.start();
      }
    });
    onUnmounted(() => {
      controller.dispose();
    });
  } else if (getCurrentScope()) {
    onScopeDispose(() => {
      controller.dispose();
    });
  }

  return {
    data: computed(() => dataRef.value),
    status: computed(() => statusRef.value),
    lastSuccess: computed(() => lastSuccessRef.value),
    refresh: () => controller.refresh(),
    dispose: () => controller.dispose(),
  };
}
