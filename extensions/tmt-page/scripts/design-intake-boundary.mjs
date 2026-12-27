// Proven from resolved modules, including packages stripped of license banners by minification.
const intakeModule = /\/node_modules\/(acorn|es-module-lexer)\/|\/src\/design-library-lower\.ts$/;

export function designIntakeBoundary(allowDesign) {
  return {
    name: 'colab-design-intake-boundary',
    moduleParsed({ id }) {
      if (!allowDesign && intakeModule.test(id))
        throw new Error(`Design intake parser entered a page build: ${id}`);
    },
    generateBundle(_options, output) {
      for (const file of Object.values(output)) {
        if (
          file.type === 'chunk' &&
          Object.keys(file.modules).some((id) => intakeModule.test(id)) &&
          (!allowDesign || file.name !== 'design-route')
        ) throw new Error(`Design intake parser escaped the lazy Design route: ${file.fileName}`);
      }
    },
  };
}
