# Analysis & Architecture: Closed-Loop Device Health State Machine

**Related Issue:** [harvester/harvester#12448](https://github.com/harvester/harvester/issues/12448)

---

## 1. Problem Statement

Following a node reboot or during concurrent VM restarts:
1. Harvester advertises vGPU allocatable resources (e.g. `nvidia.com/NVIDIA_A2-8Q: 2`) to the Kubernetes scheduler before `pcidevices-controller` re-applies the vGPU profiles to the underlying Virtual Functions (VFs).
2. During this window, VFs exist in sysfs, but `/sys/bus/pci/devices/<VF>/nvidia/current_vgpu_type` remains `0` (unprofiled / unconfigured).
3. Auto-restarting VMs (e.g., `runStrategy: RerunOnFailure`) get scheduled by Kubelet onto these uninitialized VFs, failing to start and crash-looping with:
   ```text
   vfio 0000:d8:00.5: error getting device from group: No such device
   ```
   and Kubelet admission error:
   ```text
   UnexpectedAdmissionError: cannot allocate unhealthy devices nvidia.com/NVIDIA_A2-8Q, which is unexpected
   ```
4. Once profiles are finally re-applied (~10 minutes later, one `VGPUDevice` at a time), recovering VMs grab whichever VF is ready first, frequently cross-binding onto each other's vGPUs.
5. This creates state discrepancies between VM `spec.template.spec.domain.devices.hostDevices` and the `harvesterhci.io/deviceAllocationDetails` annotation, leaving orphaned claims that block subsequent allocations.

---

## 2. Root Cause Analysis: The "Single-Way Ticket" Anti-Pattern

In the current node agent (`pcidevices-controller`), device health handling operates as a **one-way happy path**:

```
[New Device (Day 1 - Works)]
Hardware Ready ──> Profile Configured ──> Claim Created ──> DevicePlugin Starts ──> Mark Healthy

[Node Reboot (Day 2 - Fails)]
Node Boots ──> Claims Already Exist in etcd ──> DevicePlugin Starts ──> Mark Healthy (PREMATURE!)
                                                                                │
                                                                                ▼
Sysfs is NOT ready (current_vgpu_type=0) <─────────────────────────── VMs schedule & crash-loop!
```

### Key Failure Points:
1. **Unconditional Promotion on Startup:**
   In `pkg/deviceplugins/deviceplugin.go`:
   ```go
   func Create(...) *PCIDevicePlugin {
       dp := NewPCIDevicePlugin(ctx, pcidevs, resourceName)
       dp.MarkPCIDeviceAsHealthy(resourceName, pciAddressInitial) // <--- Unconditionally Healthy!
       return dp
   }
   func (dp *PCIDevicePlugin) AddDevice(...) error {
       ...
       dp.MarkPCIDeviceAsHealthy(resourceName, pdc.Spec.Address)  // <--- Unconditionally Healthy!
   }
   ```
   On agent boot, existing `PCIDeviceClaim`s are loaded from the cache and immediately promoted to `Healthy` without checking if the underlying VF is profiled or driver-bound.

2. **Incomplete State Machine (No Demotion):**
   - The device plugin only calls `MarkPCIDeviceAsUnhealthy` when a claim is **deleted**.
   - If a device loses its driver, if the NVIDIA driver pod reloads, or if a VF profile is reset on reboot, the agent never demotes the device to `Unhealthy`.

3. **Shallow Health Checks in `performCheck`:**
   In `pkg/deviceplugins/device_manager.go`:
   ```go
   for monDevID, devPath := range monitoredDevices {
       _, err := os.Stat(devPath) // devPath is /dev/vfio/<iommuGroup>
       if err == nil {
           dp.health <- deviceHealth{DevID: monDevID, Health: pluginapi.Healthy}
       }
   }
   ```
   `/dev/vfio/<iommuGroup>` exists as soon as the kernel creates the VF. However, having an IOMMU character device does **not** mean the vGPU profile is active. For NVIDIA vGPU VFs, the device is unusable until `/sys/bus/pci/devices/<VF>/nvidia/current_vgpu_type` is non-zero and matches the assigned profile ID.

---

## 3. Alternative Approaches Considered

### Option A: Cluster-Level Controller to Mark Devices Out-of-Service
- **Idea:** A leader-elected controller watches `corev1.Node` and marks all devices as inactive when a node becomes `NotReady`.
- **Shortcomings:**
  - In a single-node cluster (or when multiple nodes undergo simultaneous power loss), the leader pod dies with the node; no controller is running while the node is down.
  - Node lease grace periods (~40s) mean fast reboots (kexec / soft reboot) can bring the node back up before the cluster controller even marks it down.
  - Cannot detect local hardware/driver crashes on a node whose network remains `Ready`.

### Option B: Closed-Loop Agent State Machine (Selected Solution)
- **Idea:** Complete the state machine within the node agent and device plugin.
- **Benefits:**
  - Works universally in 1-node, multi-node, air-gapped, and fast-reboot environments.
  - Zero cross-node network dependencies or lease timing issues.
  - Self-healing: handles runtime driver crashes or reloads automatically.

---

## 4. Target State Machine Architecture

```
                       ┌────────────────────────────┐
                       │        UNREGISTERED        │
                       └──────────────┬─────────────┘
                                      │ Claim detected
                                      ▼
                       ┌────────────────────────────┐
             ┌─────────┤         UNHEALTHY          │◄────────┐
             │         │ (Default on boot/restart)  │         │
             │         └──────────────┬─────────────┘         │
             │                        │                       │
             │                        │ Probe succeeds:       │ Probe fails:
             │                        │ - Driver bound        │ - Profile reset (0)
             │                        │ - Profile active      │ - Driver unbound
             │                        ▼                       │ - Device gone
             │         ┌────────────────────────────┐         │
             │         │          HEALTHY           ├─────────┘
             │         │ (Advertised to scheduler)  │
             │         └──────────────┬─────────────┘
             │                        │
             │ Claim deleted          │ Claim deleted
             └────────────────►───────┴───────────────► Deregister
```

### State Machine Rules:
1. **Initial State on Startup = `Unhealthy`:**
   - When device plugins are created or devices are added from existing claims, their initial status is `pluginapi.Unhealthy`.
   - Kubelet reports `0` allocatable capacity at boot, keeping auto-restarting VMs safely in `Pending` instead of crash-looping.
2. **Readiness Verification Before Transitioning to `Healthy`:**
   - **Caller-Informed Classification:** The caller (`pcideviceclaim-controller`) passes `isVGPU` (derived from `skipDeviceBindingOp(pdc)`) directly into `Create` and `AddDevice`.
   - **vGPU Devices (`isVGPU: true`):**
     - Device exists in sysfs.
     - When `Unhealthy`: reads `/sys/bus/pci/devices/<addr>/nvidia/current_vgpu_type`. Transitions to `Healthy` once non-zero.
     - When already `Healthy`: uses lightweight `os.Stat` on the device directory, avoiding continuous `os.ReadFile` overhead.
   - **Regular PCI Devices (`isVGPU: false`):**
     - Device exists in sysfs (`/sys/bus/pci/devices/<addr>`).
     - Driver bound to `vfio-pci` (verified via `os.Readlink`).
     - Never touches `current_vgpu_type` or performs `os.ReadFile`.
3. **Active Demotion to `Unhealthy`:**
   - When `vgpu_controller` detects `current_vgpu_type == 0` during boot reconciliation, or if sysfs health probe fails, mark the device `Unhealthy`.
   - When `vgpu_controller` successfully writes `current_vgpu_type` and verifies the profile, mark the device `Healthy`.
