import Testing
@testable import BeautifulUI

@Suite struct FineTuneFieldTests {
    let radius = FineTuneField(id: "radius", label: "Radius", value: 28, range: 0...64)

    @Test func dragsOneStepPerTwoPoints() {
        #expect(radius.scrubbed(from: 28, dx: 20) == 38)
        #expect(radius.scrubbed(from: 28, dx: -9) == 24)
    }

    @Test func clampsToItsRange() {
        #expect(radius.scrubbed(from: 28, dx: 400) == 64)
        #expect(radius.scrubbed(from: 28, dx: -400) == 0)
        #expect(radius.clamp(-5) == 0)
    }
}

@MainActor @Suite struct FineTuneCardTests {
    @Test func duplicateFieldIDsKeepFirstFieldAndItsDefault() {
        let first = FineTuneField(id: "radius", label: "Radius", value: 12, range: 0...24)
        let duplicate = FineTuneField(id: "radius", label: "Other radius", value: 40, range: 30...64)
        let spacing = FineTuneField(id: "spacing", label: "Spacing", value: 8, range: 0...24)
        let fields = [first, spacing, duplicate]

        let card = FineTuneCard(title: "Adjust", fields: fields, types: [])
        #expect(card.fields.map(\.id) == ["radius", "spacing"])
        #expect(card.fields.first?.label == first.label)
        #expect(card.fields.first?.range == first.range)
        #expect(!card.edited)

        let editedCard = FineTuneCard(title: "Adjust", fields: fields, types: [], values: ["radius": 16])
        #expect(editedCard.edited)
    }
}
