# PCI Device Claim Architecture Redesign

## Problem Statement

Historically, the Harvester `VirtualMachine` Mutating Admission Webhook intercepted VM creation and updates, discovered missing IOMMU sibling PCI devices, and **synchronously created `PCIDeviceClaim` CRDs** in etcd.

This pattern violates core Kubernetes API design principles: **Admission webhooks must be purely functional and side-effect free**. 
If a subsequent webhook in the admission chain (e.g. ResourceQuota, PodSecurity, or a downstream validating webhook) rejects the VM, the VM object is discarded and never saved to etcd. However, the `PCIDeviceClaim` had already been committed. This caused **orphaned device claims** that permanently bound physical hardware to `vfio-pci`, making it unusable by the host or other virtual machines until manual administrative intervention.

Furthermore, admission webhooks operate under strict timeouts (typically 5–10 seconds). Performing synchronous CRUD operations against the API server inside admission webhooks introduces latency, brittle ordering dependencies, and failure modes under cluster load.

---

## Proposed Solution: The "PVC" Model

Kubernetes cleanly manages resource dependencies (such as PersistentVolumeClaims) through level-triggered, asynchronous controllers rather than admission hooks. Harvester's PCI device management adopts this exact model:

1. **Mutating Webhook (Pure In-Memory Mutation):**
   - Discovers any missing IOMMU siblings for requested PCI devices.
   - Injects them into `spec.template.spec.domain.devices.hostDevices` via JSON patch operations.
   - **Zero side-effects:** Completely decoupled from `pciClaimClient`. No CRDs are created in etcd during admission.

2. **KubeVirt & Scheduler (The "Pending" State):**
   - KubeVirt translates the VM's `hostDevices` into Pod resource requests (e.g. `requests: { "intel.com/dev": 2 }`).
   - If a device claim is still being initialized, Kubelet's device plugin has not yet advertised capacity to the node.
   - The Kubernetes scheduler places the `virt-launcher` Pod into standard `Pending` state with reason `Insufficient <resource>`.

3. **VirtualMachine Controller (The Level-Triggered Actuator):**
   - An asynchronous `OnVMChange` handler watches `VirtualMachine` objects once they are committed to etcd.
   - Scans the VM's `hostDevices` on the local node (`dev.Status.NodeName == h.nodeName`).
   - Reconciles missing claims asynchronously, with self-healing capabilities if claims are deleted or cluster state desyncs.

4. **PCIDeviceClaim Controller & Device Plugin:**
   - The `pcideviceclaim_controller` observes the new claim, permits the device in `KubeVirt.Spec.Configuration.PermittedHostDevices`, and binds the hardware to `vfio-pci`.
   - The local `PCIDevicePlugin` registers the device and reports `Healthy` status to Kubelet via gRPC `ListAndWatch`.
   - Kubelet updates `node.status.allocatable`, and the Kubernetes scheduler immediately binds the waiting `Pending` Pod.

---

## Swimlane Diagram

```text
User           API Server      Mutating      Validating    VM Controller   KubeVirt     Kubelet &
                               Webhook       Webhook       (Harvester)     Controller   Device Plugin
 ─┼─               ─┼─             ─┼─           ─┼─             ─┼─           ─┼─            ─┼─
  │                 │               │             │               │             │              │
  │ 1. Create VM    │               │             │               │             │              │
  │ (Device A)      │               │             │               │             │              │
  ├────────────────►│               │             │               │             │              │
  │                 │ 2. Mutate Req │             │               │             │              │
  │                 ├──────────────►│             │               │             │              │
  │                 │               │ 3. Inject IOMMU Sibling     │             │              │
  │                 │               │    (Add Device B to Spec)   │             │              │
  │                 │               │    *NO Side Effects!*       │             │              │
  │                 │ 4. Mutated VM │             │               │             │              │
  │                 │◄──────────────┤             │               │             │              │
  │                 │               │             │               │             │              │
  │                 │ 5. Validate   │             │               │             │              │
  │                 ├───────────────┼────────────►│               │             │              │
  │                 │               │             │ (Accept/Fail) │             │              │
  │                 │ 6. Save etcd  │             │               │             │              │
  │                 ├───────┬───────┴─────────────┴───────┬───────┴─────────────┤              │
  │                 │       │                             │                     │              │
  │                 │       │                             │ 7. Create Pod       │              │
  │                 │       │                             │    req: A & B       │              │
  │                 │       │                             │◄────────────────────┤              │
  │                 │       │                             │                     │ 8. Pod Pending
  │                 │       │                             │                     │    (No Capacity)
  │                 │       │                             │                     │◄─────────────┤
  │                 │       │ 9. Observe VM               │                     │              │
  │                 │       │◄────────────────────────────┤                     │              │
  │                 │       │                             │                     │              │
  │                 │       │ 10. Verify Authorized       │                     │              │
  │                 │       │     Parent Claim (A)        │                     │              │
  │                 │       │                             │                     │              │
  │                 │       │ 11. Create Missing Claim    │                     │              │
  │                 │       │     for Verified Sibling (B)│                     │              │
  │                 │       │◄────────────────────────────┤                     │              │
  │                 │       │                             │                     │              │
  │                 │       │                             │                     │ 12. Claim Ctlr
  │                 │       │                             │                     │     Binds VFIO
  │                 │       │                             │                     │◄─────────────┤
  │                 │       │                             │                     │              │
  │                 │       │                             │                     │ 13. Advertise
  │                 │       │                             │                     │     Capacity
  │                 │       │                             │                     │◄─────────────┤
  │                 │       │                             │                     │              │
  │                 │       │                             │                     │ 14. Sched Pod
  │                 │       │                             │                     │     to Node
  │                 │       │                             │                     │◄─────────────┤
```

---

## Security & Architectural Safeguards

Moving claim creation to an asynchronous controller introduces several cross-cutting concerns that have been strictly safeguarded:

### 1. Privilege Escalation & Authorization Boundary
- **Threat Model:** `PCIDeviceClaim` is a cluster-scoped resource that triggers host kernel driver unbinding. Non-admin tenants are only authorized to manage namespaced `VirtualMachine` objects. If the controller indiscriminately created claims for any device named in `hostDevices`, an unprivileged user could name host management NICs (e.g. `eno1`) in a VM to unbind them and take the node offline.
- **Enforcement:** Automatic claim creation is **strictly restricted to verified IOMMU siblings** of an already-claimed, authorized device (`findAuthorizedSiblingClaim`).
  - An unclaimed device is only claimed if it shares a non-empty `IOMMUGroup` on the same `NodeName` with an existing, authorized `PCIDeviceClaim`.
  - Unverified primary devices are never automatically claimed.
  - The sibling claim directly inherits the `UserName` from the authorized parent claim.

### 2. vGPU-Managed Device Exclusion
- **Context:** NVIDIA vGPU devices also surface as host devices in KubeVirt VM specs. vGPU claims require specialized lifecycle management:
  - Annotation `harvesterhci.io/skipVFIOBinding: "true"` (preserves host NVIDIA drivers instead of binding to `vfio-pci`).
  - Annotation `harvesterhci.io/overrideResourceName`.
  - `OwnerReferences` pointing to the parent `VGPUDevice`.
  - Sysfs vGPU configuration (`nvidia/current_vgpu_type`).
- **Enforcement:** `isVGPUDevice(dev)` checks `dev.Labels[v1beta1.ParentSRIOVGPUDeviceLabel]` and `h.vgpuCache.Get(dev.Name)`. vGPU devices are completely bypassed by generic claim creation, leaving claim creation strictly to `vgpu_controller.go`.

### 3. Resource Pooling Policy Inheritance (`DisableResourcePooling`)
- **Context:** On multi-function cards (such as dual-port 10G/25G NICs sharing an IOMMU group), devices share identical PCI vendor/device IDs. If pooling is enabled, Kubelet device plugin manager allocates devices by generic resource name (`intel.com/808610fb`), creating a race condition where Kubelet could allocate Port 0 (group 89) and Port 2 (group 90 from a different card), causing QEMU VFIO startup to fail (`IOMMU group is not viable`).
- **Enforcement:** `generatePCIDeviceClaim` inherits `DisableResourcePooling: authorizedParent.claim.Spec.DisableResourcePooling`. When pooling is disabled on the parent, the sibling claim also receives individual per-device resource names (`<prefix>/<dev-name>`), guaranteeing deterministic scheduling by Kubelet.

### 4. Reverse Enqueue for Boot-Time Hardware Discovery
- **Context:** During node boot, the VM controller may reconcile existing VMs before the node discovery agent completes scanning and creating `PCIDevice` CRs.
- **Enforcement:** Added indexer `v1beta1.VMByHostDeviceSpecName` (`harvesterhci.io/vm-by-host-device-spec-name`) and handler `OnPCIDeviceChange`. When a `PCIDevice` appears in etcd, any VM referencing that device in its spec is immediately re-enqueued, ensuring claims are created without waiting for manual resyncs.

### 5. Cache-Lag Free Annotation Reconciliation (`RunStrategy`)
- **Context:** Previously, `reconcileDeviceAllocationAnnotation` checked `vmiCache.Get()` to determine if a VM was running. Due to informer cache lag during VM startup or shutdown, this caused annotations to desync or skip reconciliation. Furthermore, when the mutating webhook injected sibling devices via patch, the annotation only recorded devices from the incoming template.
- **Enforcement:** Switched running state evaluation to `vmObj.RunStrategy()` (`RunStrategyHalted`). Merged newly patched IOMMU sibling host devices and converted GPUs into `harvesterhci.io/deviceAllocationDetails`, guaranteeing that both the spec and annotation record identical devices `[A, B]`.

---

## Migration & Codebase Changes

| File | Changes |
| :--- | :--- |
| `pkg/webhook/vm.go` | Removed `pciClaimClient` and synchronous claim creation. Uses `RunStrategy` in `reconcileDeviceAllocationAnnotation` and merges patched sibling devices into allocation details. |
| `pkg/webhook/mutation.go` | Removed unused `pciClaimCache` and `vmiCache` parameters from `NewPCIVMMutator`. |
| `pkg/controller/virtualmachine/virtualmachine.go` | Added `OnVMChange` and `OnPCIDeviceChange` handlers. Implemented `reconcilePCIDeviceClaims`, `findAuthorizedSiblingClaim`, and `isVGPUDevice`. |
| `pkg/controller/indexer.go` | Registered `v1beta1.VMByHostDeviceSpecName` indexer on `VirtualMachine` cache. |
| `pkg/apis/devices.harvesterhci.io/v1beta1/common.go` | Defined `VMByHostDeviceSpecName` indexer constant without import cycles. |
