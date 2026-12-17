// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "AgentMeshApp",
    platforms: [.macOS(.v14)],
    products: [
        .executable(name: "AgentMeshApp", targets: ["AgentMeshApp"])
    ],
    targets: [
        .executableTarget(
            name: "AgentMeshApp",
            path: "Sources/AgentMeshApp"
        )
    ]
)
