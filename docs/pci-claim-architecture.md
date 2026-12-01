# PCI Device Claim Architecture Redesign

## Problem Statement

Historically, the Harvester `VirtualMachine` Mutating Webhook intercepted VM creation/updates, discovered missing IOMMU sibling PCI devices, and **synchronously created `PCIDeviceClaim` CRDs** to ensure the devices were claimed for the VM.

This violates Kubernetes API design principles: **Admission Webhooks must be side-effect free**. 
If a subsequent webhook in the chain (e.g. Quota, Security, or Validating webhook) rejects the VM creation, the VM is never saved to etcd, but the `PCIDeviceClaim` has already been created. This leads to orphaned device claims blocking PCI devices permanently.

## Proposed Solution: The "PVC" Model

Kubernetes elegantly handles dependencies (like PVCs) using a level-triggered, asynchronous approach. We will adapt Harvester's PCI management to match this model:

1. **Mutating Webhook (Pure Data Integrity):** The webhook restricts itself to modifying the incoming `VirtualMachine` spec. It will inject IOMMU siblings into the VM's `hostDevices` array, but **will no longer create `PCIDeviceClaim`s**.
2. **KubeVirt & Scheduler (The "Pending" State):** KubeVirt translates the VM's `hostDevices` into Pod resources. Because the PCI device claims don't exist yet, Kubelet's device plugin hasn't advertised them. The Kubernetes scheduler elegantly leaves the Pod in `Pending` (Insufficient devices).
3. **VM Controller (The Actuator):** A new asynchronous reconciliation loop in Harvester's VM controller observes the saved VM in etcd, identifies any missing `PCIDeviceClaim`s for the requested `hostDevices`, and creates them.
4. **Device Flow:** The `pcideviceclaim-controller` processes the claims, binds the VFIO drivers, and the local `PCIDevicePlugin` advertises the capacity. The K8s scheduler sees the new capacity and binds the `Pending` Pod.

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
  │                 │       │ 10. Check PCIDeviceClaims   │                     │              │
  │                 │       │     for A and B             │                     │              │
  │                 │       │                             │                     │              │
  │                 │       │ 11. Create Missing Claims   │                     │              │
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

## Migration Plan

1. **`pkg/webhook/vm.go`:**
   - Remove `pciClaimClient v1beta1.PCIDeviceClaimClient`.
   - Remove `findAndCreateClaim` logic.
   - The mutating webhook will purely return `PatchOps` adding IOMMU siblings to `hostDevices`.

2. **`pkg/controller/virtualmachine/virtualmachine.go`:**
   - Add a new reconciliation block triggered on VM changes.
   - When a VM runs (or transitions to running), read `vm.Spec.Template.Spec.Domain.Devices.HostDevices`.
   - Verify if a `PCIDeviceClaim` exists for each host device.
   - If missing, create the `PCIDeviceClaim` owned by the `PCIDevice`.
   - *(Optional Cleanup)* When a VM stops, rely on existing garbage collection or specific cleanup logic to release the claims, similar to how PVCs or external resource providers are currently managed.
