package agent

import (
	"fmt"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	corev1informers "k8s.io/client-go/informers/core/v1"
	corev1lister "k8s.io/client-go/listers/core/v1"
	clustersdkv1alpha1 "open-cluster-management.io/sdk-go/pkg/apis/cluster/v1alpha1"
)

// MAXCPUCOUNT Constants for CPU resource counts
const MAXCPUCOUNT = float64(100)
const MINCPUCOUNT = float64(0)

// MAXMEMCOUNT Constants for CPU resource counts
const MAXMEMCOUNT = float64(100)
const MINMEMCOUNT = float64(0)

// WORKER NODE LABEL
var workerNodeSelector = labels.Set{"node-role.kubernetes.io/worker": ""}.AsSelector()

type Score struct {
	nodeLister        corev1lister.NodeLister
	useRequested      bool
	enablePodOverhead bool
	podLister         corev1lister.PodLister
}

func NewScore(nodeInformer corev1informers.NodeInformer, podInformer corev1informers.PodInformer) *Score {
	return &Score{
		nodeLister:        nodeInformer.Lister(),
		podLister:         podInformer.Lister(),
		enablePodOverhead: true,
		useRequested:      true,
	}
}

func (s *Score) calculateScore() (cpuScore int32, memScore int32, err error) {
	// Get amount of CPU available on cluster
	cpuAvailable, err := s.calculateClusterAvailable(string(v1.ResourceCPU))
	if err != nil {
		return 0, 0, err
	}

	// Get amount of Mmeory available on cluster
	memAvailable, err := s.calculateClusterAvailable(string(v1.ResourceMemory))
	if err != nil {
		return 0, 0, err
	}

	// Normalize score and return
	return s.normalizeScore(cpuAvailable, memAvailable)
}

// Normalize the score with the logic of ScoreNormalizer
func (s *Score) normalizeScore(cpuAvailable, memAvailable float64) (cpuScore int32, memScore int32, err error) {

	cpuScoreNormalizer := clustersdkv1alpha1.NewScoreNormalizer(MINCPUCOUNT, MAXCPUCOUNT)
	cpuScore, err = cpuScoreNormalizer.Normalize(cpuAvailable)
	if err != nil {
		return 0, 0, err
	}

	memScoreNormalizer := clustersdkv1alpha1.NewScoreNormalizer(MINMEMCOUNT, MAXMEMCOUNT)
	memScore, err = memScoreNormalizer.Normalize(memAvailable)
	if err != nil {
		return 0, 0, err
	}

	return cpuScore, memScore, nil
}

func (s *Score) calculateClusterAvailable(resourceName string) (float64, error) {
	nodes, err := s.nodeLister.List(workerNodeSelector)
	if err != nil {
		return 0, err
	}

	fmt.Println(nodes)

	var totalAllocatable float64
	for _, node := range nodes {
		// Skip any unschedulable nodes
		if node.Spec.Unschedulable {
			continue
		}

		if resourceName == "memory" {
			fmt.Println(node.Status.Allocatable.Memory().AsApproximateFloat64())
		}

		// Get allocatable resource value from node
		alloc, exists := node.Status.Allocatable[v1.ResourceName(resourceName)]
		if exists {
			totalAllocatable += alloc.AsApproximateFloat64()
		}
	}
	fmt.Printf("Resouce: %s, value: %v", resourceName, totalAllocatable)

	// Get total resource usage from cluster
	totalUsage, err := s.calculateTotalUsage(resourceName)
	if err != nil {
		return 0, err
	}

	available := totalAllocatable - totalUsage
	return available, nil
}

func (s *Score) calculateTotalUsage(resourceName string) (float64, error) {
	list, err := s.podLister.List(workerNodeSelector)
	if err != nil {
		return 0, err
	}

	var podRequests float64
	for _, pod := range list {
		// Skip completed pods or pods that have released resources
		if pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed || pod.DeletionTimestamp != nil {
			continue
		}

		// Calculate resource requests for each container in the pod
		for i := range pod.Spec.Containers {
			container := &pod.Spec.Containers[i]
			value := s.getRequestForResource(resourceName, &container.Resources.Requests, !s.useRequested)
			podRequests += value
		}

		// Calculate resource requests for the Init container
		for i := range pod.Spec.InitContainers {
			container := &pod.Spec.Containers[i]
			value := s.getRequestForResource(resourceName, &container.Resources.Requests, !s.useRequested)
			if podRequests < value {
				podRequests = value
			}
		}

		// If overhead is being utilized, add to the total request for the pod
		if pod.Spec.Overhead != nil && s.enablePodOverhead {
			if quantity, found := pod.Spec.Overhead[v1.ResourceName(resourceName)]; found {
				podRequests += quantity.AsApproximateFloat64()
			}
		}
	}
	return podRequests, nil
}

func (s *Score) getRequestForResource(resource string, requests *v1.ResourceList, nonZero bool) float64 {
	if requests == nil {
		return 0
	}

	switch resource {
	case string(v1.ResourceCPU):
		if _, found := (*requests)[v1.ResourceCPU]; !found && nonZero {
			return 100
		}
		return requests.Cpu().AsApproximateFloat64()

	case string(v1.ResourceMemory):
		if _, found := (*requests)[v1.ResourceMemory]; !found && nonZero {
			return 200 * 1024 * 1024
		}
		return requests.Memory().AsApproximateFloat64()

	default:
		quantity, found := (*requests)[v1.ResourceName(resource)]
		if !found {
			return 0
		}
		return quantity.AsApproximateFloat64()
	}
}
